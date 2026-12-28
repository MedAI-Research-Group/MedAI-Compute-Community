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
	batch      uint
}

// IdleCandidateToken binds an application to a device allocation and container run.
// Possession alone never authorizes a return.
func IdleCandidateToken(a model.GPUAllocation, run string) string {
	return gpustatus.CandidateToken(a, run)
}

func idlePublicCard(c GPUCard) bool {
	return c.State == "allocated" && c.instanceID != 0 && c.Engine && c.Health == "正常" && !c.Isolated &&
		c.Probe == "" && c.Utilization == 0 && c.UsedMiB == 0
}

// Use exactly the dashboard's sample window and live workspace visibility.
// Do not trust a client-provided device index, instance ID or owner.
func resolveIdleCandidate(ctx context.Context, db *gorm.DB, r model.GPURequest, cap *nodeResources) (idleCandidate, bool) {
	var miss idleCandidate
	if cap == nil || cap.gpuUnavailable || cap.pool(r.OwnerID) != 0 || !value(cap.node.IsOnShelf) {
		return miss, false
	}
	var user system.SysUser
	if db.First(&user, r.OwnerID).Error != nil || user.AuthorityId != system.MedAIMemberAuthority ||
		user.UUID.String() != r.OwnerUUID || user.SessionVersion != r.SessionVersion || !user.ComputeAccessEnabled() {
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
	snap := gpustatus.Snapshot{At: time.Now().UTC(), NodeID: r.NodeID, Devices: map[string]gpustatus.Device{}}
	if snap.MeasureIdle(db) != nil {
		return miss, false
	}
	for _, a := range rows {
		run := snap.IdleRun(a.ID)
		if run == "" || a.OwnerID == r.OwnerID || a.Pending || (r.IdleAllocation != 0 && a.ID != r.IdleAllocation) ||
			IdleCandidateToken(a, run) != r.IdleCandidate || slices.Contains(p.ExemptIDs, a.InstanceID) {
			continue
		}
		c := cap.card(a.Device)
		if c == nil || !idlePublicCard(*c) || c.instanceID != a.InstanceID || !cap.eligible(a.Device, 0, false) {
			return miss, false
		}
		snap.Devices[a.Device] = gpustatus.Device{State: c.State, InstanceID: a.InstanceID, Requestable: true}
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
		target := idleCandidate{allocation: a, source: inst, run: run, batch: a.ID}
		// A single idle card is sufficient to join. Switching requires the entire group.
		seen := 0
		for _, other := range rows {
			if other.InstanceID != inst.ID {
				continue
			}
			card := cap.card(other.Device)
			if other.OwnerID != a.OwnerID || other.Pending || !slices.Contains(inst.GPUDeviceIDs, other.Device) || snap.IdleRun(other.ID) != run ||
				card == nil || card.instanceID != inst.ID || !idlePublicCard(*card) || !cap.eligible(other.Device, 0, false) {
				target.batch = 0
				break
			}
			target.batch = min(target.batch, other.ID)
			seen++
		}
		if seen != len(inst.GPUDeviceIDs) {
			target.batch = 0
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
	admission := queueContext(ctx, r.ID, false)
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
	if !ok || current.batch == 0 || current.batch != expected.batch || value(current.source.ContainerId) != value(expected.source.ContainerId) ||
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
		c := cap.card(id)
		if c == nil || !idlePublicCard(*c) || c.instanceID != current.source.ID {
			return false
		}
		c.State = "available"
	}
	if reserveQueue(admission, resources, r.InstanceID) != nil {
		return false
	}
	cap.forMember(r.OwnerID, r.AllowBorrow)
	return cap.checkCapacity(spec) == nil
}

// Caller holds provisionMu throughout. An irreversible attempt has a unique,
// durable claim shared by every candidate card of this instance allocation.
func tryDemandRelease(ctx context.Context, db *gorm.DB, r *model.GPURequest, applicant model.Instance, spec instanceSpec, cap *nodeResources, p model.GPUQueuePolicy) (bool, error) {
	if r.IdleClaim != nil || r.IdleAllocation == 0 || r.OriginalCID != value(applicant.ContainerId) ||
		value(applicant.ContainerStatus) == "running" && applicant.ProvisionedSpec.GpuCount > 0 {
		return false, nil
	}
	var a model.GPUAllocation
	if err := db.First(&a, r.IdleAllocation).Error; err != nil {
		return false, err
	}
	status, reason := "skipped", "candidate_changed"
	candidate, ok := resolveIdleCandidate(ctx, db, *r, cap)
	if ok && candidate.batch != 0 && checkSwitchSettled(ctx, a.InstanceID) == nil && demandStillNeeded(ctx, db, *r, spec, p, candidate) {
		claim := func() bool {
			if !demandStillNeeded(ctx, db, *r, spec, p, candidate) {
				return false
			}
			result := db.Model(&model.GPURequest{}).Where("id = ? AND version = ? AND status = 'queued' AND idle_claim IS NULL", r.ID, r.Version).Update("idle_claim", candidate.batch)
			if result.Error != nil || result.RowsAffected != 1 {
				return false
			}
			r.IdleClaim = &candidate.batch
			return true
		}
		status, reason = releaseDemandIdle(ctx, candidate.source, candidate.run, claim)
	} else if ok {
		reason = "capacity_or_group_protected"
	}
	released := status == "released"
	if released || status == "failed" || r.IdleClaim != nil || a.ReleasedAt != nil {
		r.IdleCandidate = ""
	}
	if r.IdleDecision == reason && r.IdleCandidate != "" {
		return false, nil
	}
	r.IdleDecision = reason
	if !released {
		r.Reason = "暂未获得可用显卡，继续排队"
	}
	event := IdleOutcome{InstanceID: a.InstanceID, owner: a.OwnerID, Status: status, release: true, code: reason}.Event()
	event.Target = fmt.Sprintf("queue.%d/%d", r.ID, a.ID)
	event.Policy = "idle.demand.v1"
	durable := context.WithoutCancel(ctx)
	err := db.WithContext(durable).Transaction(func(tx *gorm.DB) error {
		if err := saveRequest(tx, r); err != nil {
			return err
		}
		return audit.RecordSystemTx(tx, event)
	})
	if err != nil {
		return false, err
	}
	if released {
		key := fmt.Sprintf("idle-demand:%d:%d", r.ID, a.ID)
		msg := fmt.Sprintf("实例 #%d 于 %s 因其他成员申请用卡，已归还闲置 GPU 并切回无卡开发，环境和工作目录已保留。", a.InstanceID, planTime(time.Now()))
		if err := Notify(durable, a.OwnerID, "idle", key, msg); err != nil {
			return false, err
		}
	}
	return released, nil
}
