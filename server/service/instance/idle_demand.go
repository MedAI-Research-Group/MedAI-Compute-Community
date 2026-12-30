package instance

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/service/audit"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpustatus"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"gorm.io/gorm"
)

type idleCandidate struct {
	allocation model.GPUAllocation
	source     model.Instance
	run        string
	// The smallest active allocation ID gives every card of this instance
	// the same unique stop claim. Zero means the group cannot be released.
	claimAllocationID uint
}

func (cap *nodeResources) idleCardFor(device string, instanceID uint, allowBorrow bool) *GPUCard {
	c := cap.card(device)
	if c == nil || c.instanceID != instanceID || !cap.idleRequestable(*c, allowBorrow) {
		return nil
	}
	return c
}

func (cap *nodeResources) idleRequestable(c GPUCard, allowBorrow bool) bool {
	// An expired, previously successful check permits a request only. The
	// normal inventory still excludes the card from every actual allocation.
	return cap.eligible(c.UUID, 0, allowBorrow) && !c.RequestsPaused && c.HostReason == "" && c.hostPhase == "" &&
		c.State == "allocated" && c.instanceID != 0 && c.Health == "正常" && !c.Isolated &&
		c.Probe == "" && c.Utilization == 0 && c.UsedMiB == 0 &&
		(c.Engine || c.Verification == "expired" && c.matchesVerifiedAttempt() && GPUChecksEnabled())
}

// Use exactly the dashboard's sample window and live workspace visibility.
// Do not trust a client-provided device index, instance ID or owner.
func resolveIdleCandidate(ctx context.Context, db *gorm.DB, r model.GPURequest, cap *nodeResources) (idleCandidate, bool) {
	var miss idleCandidate
	if cap == nil || cap.gpuUnavailable || cap.pool(r.OwnerID) != 0 || !value(cap.node.IsOnShelf) {
		return miss, false
	}
	var user system.SysUser
	if db.First(&user, r.OwnerID).Error != nil || !user.CanUsePersonalTools() ||
		user.UUID.String() != r.OwnerUUID || user.SessionVersion != r.SessionVersion {
		return miss, false
	}
	p, err := idlePolicy(db)
	if err != nil {
		return miss, false
	}
	var rows []model.GPUAllocation
	if db.Where("node_id = ? AND released_at IS NULL", r.NodeID).Order("id").Find(&rows).Error != nil {
		return miss, false
	}
	snap := cap.idleSnapshot(r.NodeID, time.Now().UTC())
	if snap.MeasureIdle(db) != nil {
		return miss, false
	}
	for _, a := range rows {
		run := snap.IdleRun(a.ID)
		if run == "" || a.OwnerID == r.OwnerID || a.Pending || (r.IdleAllocation != 0 && a.ID != r.IdleAllocation) ||
			gpustatus.CandidateToken(a, run) != r.IdleCandidate || slices.Contains(p.ExemptIDs, a.InstanceID) {
			continue
		}
		c := cap.idleCardFor(a.Device, a.InstanceID, r.AllowBorrow)
		if c == nil {
			return miss, false
		}
		// A public card must not bypass the borrowing or workspace checks for
		// a contributed card attached to the same instance.
		for _, other := range rows {
			if other.InstanceID == a.InstanceID && cap.idleCardFor(other.Device, a.InstanceID, r.AllowBorrow) != nil {
				snap.Devices[other.Device] = gpustatus.Device{
					State: "allocated", InstanceID: a.InstanceID, Requestable: true,
					Contributed: cap.owners[other.Device].OwnerID != 0,
				}
			}
		}
		viewer := &request.CustomClaims{BaseClaims: request.BaseClaims{ID: user.ID, UUID: user.UUID, SessionVersion: user.SessionVersion, AuthorityId: user.AuthorityId, ComputeRole: user.ComputeRole}}
		view, err := snap.View(db, viewer, time.Now().UTC(), utils.PulseGPUWorkspace)
		if err != nil || view[a.Device].IdleCandidate != r.IdleCandidate {
			return miss, false
		}
		var inst model.Instance
		if db.First(&inst, a.InstanceID).Error != nil || value(inst.UserId) != int64(a.OwnerID) ||
			value(inst.NodeId) != int64(a.NodeID) || value(inst.ContainerId) != c.container || value(inst.ContainerStatus) != "running" ||
			inst.ProvisionedSpec == nil || inst.ProvisionedSpec.GpuCount != int64(len(inst.GPUDeviceIDs)) || !slices.Contains(inst.GPUDeviceIDs, a.Device) {
			return miss, false
		}
		target := idleCandidate{allocation: a, source: inst, run: run, claimAllocationID: a.ID}
		// A single idle card is sufficient to join. Switching requires the entire group.
		seen := 0
		for _, other := range rows {
			if other.InstanceID != inst.ID {
				continue
			}

			if other.OwnerID != a.OwnerID || other.Pending || !slices.Contains(inst.GPUDeviceIDs, other.Device) || snap.IdleRun(other.ID) != run ||
				view[other.Device].IdleCandidate != gpustatus.CandidateToken(other, run) {
				target.claimAllocationID = 0
				break
			}
			target.claimAllocationID = min(target.claimAllocationID, other.ID)
			seen++
		}
		if seen != len(inst.GPUDeviceIDs) {
			target.claimAllocationID = 0
		}
		return target, true
	}
	return miss, false
}

// A queued applicant must be next for this pool and able to use the capacity
// after all holds and reservations. Simulate the switch on a private snapshot.
func demandStillNeeded(ctx context.Context, db *gorm.DB, r model.GPURequest, spec instanceSpec, p model.GPUQueuePolicy, expected idleCandidate) bool {
	rows, err := activeRequests(db)
	if err != nil {
		return false
	}
	now := gpuNow(ctx)
	queueOrder(db, rows, p, now)
	var node computenode.ComputeNode
	if db.First(&node, r.NodeID).Error != nil || !value(node.IsOnShelf) {
		return false
	}
	// A delayed application must still be usable by the same instance. The
	// normal capacity calculation excludes this container from its probe.
	applicant, err := queueOwner(db, &r)
	if err != nil || value(applicant.ContainerId) != r.OriginalCID || checkSwitchSettled(ctx, applicant.ID) != nil ||
		queueImage(ctx, applicant, &node) != nil {
		return false
	}
	state, devices, err := reconcileState(ctx, &applicant, &node)
	if err != nil || (state != "running" && state != "created" && state != "exited" && state != "stopped") ||
		state == "running" && (len(devices) != 0 || applicant.ProvisionedSpec.GpuCount != 0) {
		return false
	}
	expireSwitchPreviews()
	if _, held := switchPreviews[applicant.ID]; held {
		return false
	}
	admission := WithGPUChoices(queueContext(ctx, r.ID, false), r.GPUChoices)
	resources, err := resourcesBeforeQueue(admission, []computenode.ComputeNode{node}, r.InstanceID)
	if err != nil {
		return false
	}
	cap := resources[int64(node.ID)]
	found := false
	for _, q := range rows {
		if q.ID == r.ID {
			if q.Status != "queued" || q.Version != r.Version || q.IdleCandidate != r.IdleCandidate || q.FinishedAt != nil || q.IdleClaim != nil {
				return false
			}
			found = true
			break
		}
		if (q.Status == "queued" || q.Status == "booked") && (q.StartsAt == nil || !q.StartsAt.After(now)) && cap.compete(q, r) {
			return false
		}
	}
	if !found || checkComputeQuota(admission, r.OwnerID, r.InstanceID, spec) != nil {
		return false
	}
	current, ok := resolveIdleCandidate(ctx, db, r, cap)
	if !ok || current.claimAllocationID == 0 || current.claimAllocationID != expected.claimAllocationID || value(current.source.ContainerId) != value(expected.source.ContainerId) ||
		!slices.Equal(current.source.GPUDeviceIDs, expected.source.GPUDeviceIDs) {
		return false
	}
	available := *cap
	available.cards = slices.Clone(cap.cards)
	if reserveQueue(admission, map[int64]*nodeResources{int64(node.ID): &available}, r.InstanceID) != nil {
		return false
	}
	available.forMember(r.OwnerID, r.AllowBorrow)
	if available.gpuSlots(spec) >= spec.GpuCount {
		return false
	}
	old := current.source.ProvisionedSpec
	cpu, err := switchPreset(*old, &node, 0)
	if err != nil {
		return false
	}
	cap.cpu += old.CpuCores - cpu.CpuCores
	cap.memory += old.MemoryGb - cpu.MemoryGb
	for _, id := range current.source.GPUDeviceIDs {
		c := cap.idleCardFor(id, current.source.ID, r.AllowBorrow)
		if c == nil {
			return false
		}
		c.State = "available"
	}
	if reserveQueue(admission, resources, r.InstanceID) != nil {
		return false
	}
	cap.forMember(r.OwnerID, r.AllowBorrow)
	return cap.canDispatch(spec, r)
}

// Caller holds provisionMu throughout. An irreversible attempt has a unique,
// durable claim shared by every candidate card of this instance allocation.
func tryDemandRelease(ctx context.Context, db *gorm.DB, r *model.GPURequest, applicant model.Instance, spec instanceSpec, cap *nodeResources, p model.GPUQueuePolicy) (bool, error) {
	if r.IdleClaim != nil || r.IdleAllocation == 0 || r.OriginalCID != value(applicant.ContainerId) {
		return false, nil
	}
	var a model.GPUAllocation
	if err := db.First(&a, r.IdleAllocation).Error; err != nil {
		return false, err
	}
	status, reason := "skipped", "candidate_changed"
	candidate, ok := resolveIdleCandidate(ctx, db, *r, cap)
	if ok && candidate.claimAllocationID != 0 && checkSwitchSettled(ctx, a.InstanceID) == nil && demandStillNeeded(ctx, db, *r, spec, p, candidate) {
		d := &demandReview{idleCandidate: candidate, request: r, needed: func() bool {
			return demandStillNeeded(ctx, db, *r, spec, p, candidate)
		}}
		status, reason = d.release(ctx)
		if status == "released" {
			// Only the committed CPU handoff authorizes a check. Include cards
			// whose proof expired while the replacement was being prepared.
			var expired []string
			for _, id := range candidate.source.GPUDeviceIDs {
				if c := cap.card(id); c != nil && c.Proof != nil && !time.Now().Before(c.Proof.ExpiresAt) {
					expired = append(expired, id)
				}
			}
			if len(expired) != 0 {
				go verifyReturnedGPUs(r.NodeID, expired)
			}
			return true, nil
		}
	} else if ok {
		reason = "capacity_or_group_protected"
	}
	return false, finishDemandReview(db.WithContext(context.WithoutCancel(ctx)), r, a, status, reason)
}

func finishDemandReview(db *gorm.DB, r *model.GPURequest, a model.GPUAllocation, status, reason string) error {
	if r.IdleDecision == reason && status == "skipped" && a.ReleasedAt == nil {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if status == "failed" || a.ReleasedAt != nil {
			r.IdleCandidate = ""
		}
		r.Reason = "暂未获得可用显卡，继续排队"
		return recordDemandDecision(tx, r, a, status, reason)
	})
}

func recordDemandDecision(tx *gorm.DB, r *model.GPURequest, a model.GPUAllocation, status, reason string) error {
	r.IdleDecision = reason
	if err := saveRequest(tx, r); err != nil {
		return err
	}
	event := IdleOutcome{InstanceID: a.InstanceID, owner: a.OwnerID, Status: status, release: true, code: reason}.Event()
	event.Target = fmt.Sprintf("queue.%d/%d", r.ID, a.ID)
	event.Policy = "idle.demand.v1"
	return audit.RecordSystemTx(tx, event)
}

// Publish the queue decision and outbox entry with the verified CPU binding.
// Keep the caller's version intact until the outer transaction commits.
func (d *demandReview) publish(tx *gorm.DB) error {
	d.published = *d.request
	d.published.IdleCandidate = ""
	d.published.Reason = "闲置显卡已归还，验证通过后按队列顺序分配"
	a := d.allocation
	if err := recordDemandDecision(tx, &d.published, a, "released", "gpu_returned"); err != nil {
		return err
	}
	key := fmt.Sprintf("idle-demand:%d:%d", d.request.ID, a.ID)
	msg := fmt.Sprintf("实例 #%d 于 %s 因其他成员申请用卡，已归还闲置 GPU 并切回无卡开发，环境和工作目录已保留。", a.InstanceID, planTime(tx.NowFunc()))
	return notifyTx(tx, a.OwnerID, "idle", key, msg, true, 0)
}
