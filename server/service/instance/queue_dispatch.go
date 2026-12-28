package instance

import (
	"context"
	"errors"
	"fmt"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
	"time"
)

func claimQueue(ctx context.Context, r *model.GPURequest, allowRunning, automatic bool, now time.Time) error {
	db := global.GVA_DB.WithContext(ctx)
	// Refresh linked grants before comparing the queued session version.
	if err := checkSwitchUser(ctx, r.OwnerID, 0); err != nil {
		return errQueueChanged
	}
	inst, err := queueOwner(db, r)
	if err != nil || r.Status != "held" || r.Deadline == nil || !now.Before(*r.Deadline) {
		return errQueueChanged
	}
	if r.ShortJob && (r.EndsAt == nil || !r.EndsAt.After(now.Add(6*time.Minute))) {
		return errors.New("距短任务关机不足 6 分钟，请重新排队")
	}
	if automatic && value(inst.ContainerId) != r.OriginalCID {
		return errQueueChanged
	}
	if value(inst.ContainerStatus) == "running" {
		if !allowRunning {
			return errors.New("请确认中断当前会话后再领取")
		}
		if automatic {
			node, err := containerNode(ctx, &inst)
			if err != nil {
				return errQueueChanged
			}
			run, err := switchActivity(ctx, &inst, node)
			if err != nil || run == "" || run != r.OriginalRun {
				return errSwitchBusy
			}
		}
	}
	if r.TrainingRunID != 0 && (trainingDispatchFrom(ctx) == nil || !time.Now().Before(*r.Deadline)) {
		return errQueueChanged
	}
	r.Status = "starting"
	if err := saveRequest(db, r); err != nil {
		return err
	}
	// A crash after this point is reconciled by inspecting the instance, never
	// by replaying a potentially destructive switch.
	ctx = WithGPUBorrowing(ctx, r.AllowBorrow)
	ctx = WithGPUChoices(ctx, r.GPUChoices)
	admission := queueAdmission{id: r.ID}
	if r.ShortJob {
		admission.shortUntil = r.EndsAt
	}
	err = SwitchSpecLocked(context.WithValue(ctx, queueAdmissionKey{}, admission), r.InstanceID, r.GPUs, allowRunning)
	db = global.GVA_DB.WithContext(context.WithoutCancel(ctx))
	if err != nil {
		if r.TrainingRunID != 0 {
			finishRequest(r, time.Now().UTC(), "failed", "自动开机失败，未启动训练，请核对实例和设备后重新提交")
			return saveRequest(db, r)
		}
		r.Status = "held"
		r.AutoStart = false
		r.Reason = "未完成开机，请检查任务和设备后手动领取"
		if saveRequest(db, r) != nil {
			return errQueueChanged
		}
		return errors.New(r.Reason)
	}
	finishRequest(r, time.Now().UTC(), "started", "已启动")
	if d := trainingDispatchFrom(ctx); d != nil {
		return d.launch(ctx, db, r)
	}
	return saveRequest(db, r)
}

func queueNotice(ctx context.Context, r model.GPURequest, kind, what string) error {
	key := fmt.Sprintf("queue:%d:%d:%s", r.ID, r.Version, kind)
	return Notify(ctx, r.OwnerID, kind, key, fmt.Sprintf("实例 #%d · %s", r.InstanceID, what))
}

type protectedQueue struct {
	choices []model.GPUChoice
	pool    uint
	borrow  bool
	until   time.Time
}

func ProcessQueue(ctx context.Context) error {
	return ProcessQueueWithClock(ctx, time.Now)
}

// ProcessQueueWithClock evaluates the dispatch window and inventory on the
// same clock. Actual activation still rechecks authorization in real time.
func ProcessQueueWithClock(ctx context.Context, clock func() time.Time) error {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	return processQueueLocked(ctx, clock)
}

func processQueueLocked(ctx context.Context, clock func() time.Time) error {
	ctx = context.WithValue(ctx, gpuClockKey{}, clock)
	now := gpuNow(ctx)
	db := global.GVA_DB.WithContext(ctx)
	rows, err := activeRequests(db)
	if err != nil || len(rows) == 0 {
		return err
	}
	p, err := queuePolicy(db)
	if err != nil {
		return err
	}
	queueOrder(db, rows, p, now)
	blocked := map[uint][]protectedQueue{}
	for i := range rows {
		r := &rows[i]
		if err := dispatchOne(ctx, db, r, now, p, blocked); err != nil {
			return err
		}
	}
	return nil
}
func dispatchOne(ctx context.Context, db *gorm.DB, r *model.GPURequest, now time.Time, p model.GPUQueuePolicy, blocked map[uint][]protectedQueue) error {
	// A durable stop intent without a published result survived an interruption.
	// Resolve it before ordinary admission can clear the candidate or end the request.
	if r.IdleClaim != nil && r.IdleCandidate != "" {
		var a model.GPUAllocation
		if err := db.First(&a, r.IdleAllocation).Error; err != nil {
			return err
		}
		if err := finishDemandReview(db, r, a, "failed", "switch_unverified"); err != nil {
			return err
		}
	}
	inst, err := queueOwner(db, r)
	if err != nil {
		finishRequest(r, now, "cancelled", "账号授权或实例归属已变化")
		return saveRequest(db, r)
	}
	if err := checkSwitchSettled(ctx, inst.ID); err != nil {
		return nil
	}
	if r.Status == "starting" {
		node, err := containerNode(ctx, &inst)
		if err != nil {
			return nil
		}
		state, devices, err := reconcileState(ctx, &inst, node)
		if err != nil || state == "unknown" {
			return nil
		}
		if r.TrainingRunID != 0 {
			finishRequest(r, now, "failed", "切换期间服务中断，未重试训练，请核对实例和设备")
			return saveRequest(db, r)
		}
		if state == "running" && inst.ProvisionedSpec.GpuCount == r.GPUs && int64(len(devices)) == r.GPUs && matchesGPUChoices(devices, r.GPUChoices) {
			finishRequest(r, now, "started", "已核实开机")
		} else {
			r.Status = "queued"
			r.Priority = true
			r.AutoStart = false
			r.HeldAt = nil
			r.Deadline = nil
			r.Reason = "开机中断，保留优先级"
		}
		return saveRequest(db, r)
	}
	if r.Status == "authorization" {
		return admitApprovedTraining(ctx, db, r, inst, p, now)
	}
	// A future training slot is bound to the original running CPU session.
	// Do not release a booking on a transient Docker inspection failure.
	if r.TrainingRunID != 0 && r.StartsAt != nil && r.StartsAt.After(now) {
		run, err := queuedTraining(db, r)
		if err != nil {
			return err
		}
		reason := ""
		switch {
		case computeReleased(value(inst.ContainerStatus)) || value(inst.ContainerId) != r.OriginalCID:
			reason = dispatchGrantChanged
		case value(inst.ContainerStatus) == "running":
			if !sameTrainingSource(&run, r, inst) {
				reason = dispatchGrantChanged
			} else if aead, err := trainingCipher(); err != nil {
				reason = dispatchKeyUnavailable
			} else if plaintext, err := aead.Open(nil, nil, run.DeferredCommand, trainingAAD(&run, inst, r)); err != nil {
				reason = dispatchDataInvalid
			} else {
				clear(plaintext)
				if node, err := containerNode(ctx, &inst); err == nil {
					if _, boot, err := shutdownRun(ctx, inst, node); err == nil && boot != run.Boot {
						reason = dispatchGrantChanged
					}
				}
			}
		}
		if reason != "" {
			finishRequest(r, now, "failed", reason)
			return saveRequest(db, r)
		}
	}
	if r.Status == "queued" && r.StartsAt != nil && r.StartsAt.After(now) {
		return nil
	}
	if r.Status == "booked" && r.StartsAt.After(now) {
		if r.StartsAt.Sub(now) <= 10*time.Minute {
			return queueNotice(ctx, *r, "reservation", "预约即将开始")
		}
		return nil
	}
	if (r.ShortJob && (r.EndsAt == nil || !r.EndsAt.After(now.Add(6*time.Minute)))) || (r.EndsAt != nil && !now.Before(*r.EndsAt)) || (r.Deadline != nil && !now.Before(*r.Deadline)) {
		finishRequest(r, now, "expired", "领取或预约已过期")
		if err := saveRequest(db, r); err != nil {
			return err
		}
		if r.TrainingRunID != 0 {
			return nil // The training reconciler sends the selected notification once.
		}
		return queueNotice(ctx, *r, "expiry", r.Reason)
	}

	if r.TrainingRunID != 0 && r.Status == "held" {
		return dispatchTraining(ctx, db, r, inst)
	}
	node, err := containerNode(ctx, &inst)
	if err != nil {
		return nil
	}
	spec, err := switchPreset(*inst.ProvisionedSpec, node, r.GPUs)
	if err != nil {
		return nil
	}
	spec.SystemDiskGb = 0
	authorized := WithGPUChoices(queueContext(ctx, r.ID, false), r.GPUChoices)
	if r.GPUs > p.MaxCards || checkComputeQuota(authorized, r.OwnerID, r.InstanceID, spec) != nil {
		finishRequest(r, now, "cancelled", "额度或多卡授权不足，请复核后重新申请")
		if err := saveRequest(db, r); err != nil {
			return err
		}
		if r.TrainingRunID != 0 {
			return nil
		}
		return queueNotice(ctx, *r, "queue", r.Reason)
	}
	if r.Status != "held" {
		// Use the same admission window for reservations and final claims.
		free, err := remainingResources(authorized, []computenode.ComputeNode{*node}, inst.ID)
		if err != nil {
			return err
		}
		cap := free[int64(node.ID)]
		pool := cap.pool(r.OwnerID)
		cap.forMember(r.OwnerID, r.AllowBorrow)
		if len(r.GPUChoices) > 0 && !cap.gpuUnavailable {
			ids, err := cap.resolveChoices(r.GPUChoices, r.GPUs)
			if err != nil {
				finishRequest(r, now, "cancelled", "指定显卡的编号、设备或使用资格已变化，请重新选卡")
				return saveRequest(db, r)
			}
			if !cap.respectsPublicPriority(ids, r.OwnerID) {
				const reason = "公共卡优先，暂不能借用指定贡献卡，可修改选卡或等待"
				if r.Reason != reason {
					r.Reason = reason
					return saveRequest(db, r)
				}
				return nil
			}
		}
		if r.Status == "queued" {
			for _, prior := range blocked[r.NodeID] {
				if canBackfill(*r, now, prior.until) {
					continue
				}
				if len(prior.choices) > 0 {
					cap.withholdChoices(prior.choices, "候补优先")
					continue
				}
				if prior.pool == pool && (len(cap.owners) == 0 || prior.borrow || !r.AllowBorrow || pool != 0) {
					return nil
				}
				for i := range cap.cards {
					c := &cap.cards[i]
					if cap.eligible(c.UUID, prior.pool, prior.borrow) && c.State == "available" && cap.holds[c.UUID].Status != "held" {
						c.State = "reserved"
					}
				}
			}
		}
		if !cap.canDispatch(spec, *r) {
			if r.IdleCandidate != "" && r.Status == "queued" && r.StartsAt == nil && !cap.gpuUnavailable && cap.gpuSlots(spec) < spec.GpuCount {
				released, err := tryDemandRelease(ctx, db, r, inst, spec, cap, p)
				if err != nil {
					return err
				}
				if released {
					// Re-run normal admission against verified post-switch capacity.
					return dispatchOne(ctx, db, r, gpuNow(ctx), p, blocked)
				}
			}
			if r.Status == "booked" {
				r.Status = "queued"
				r.Priority = true
				r.Reason = "预约暂时无法兑现，已优先候补，可改期"
				if err := saveRequest(db, r); err != nil {
					return err
				}
				if err := queueNotice(ctx, *r, "reservation", r.Reason); err != nil {
					return err
				}
			}
			if r.Priority || now.Sub(r.CreatedAt) >= time.Duration(p.StarveMinutes)*time.Minute {
				limit := estimateQueueStart(authorized, db, now, *node, cap, spec)
				blocked[r.NodeID] = append(blocked[r.NodeID], protectedQueue{choices: r.GPUChoices, pool: pool, borrow: r.AllowBorrow, until: limit})
				if !r.Priority && r.GPUs > 1 {
					reason := "长期等待，优先凑齐所需显卡"
					if !limit.IsZero() {
						reason += "，预计 " + planTime(limit) + "，以实际归还为准"
					}
					if r.Reason != reason {
						r.Reason = reason
						return saveRequest(db, r)
					}
				}
			}
			return nil
		}
		delta := queueTarget(r.GPUs)
		if value(inst.ContainerStatus) == "running" {
			if inst.ProvisionedSpec.GpuCount > 0 {
				finishRequest(r, now, "cancelled", "实例已分配 GPU")
				return saveRequest(db, r)
			}
			delta.Running = 0
			delta.CPU = max(0, delta.CPU-inst.ProvisionedSpec.CpuCores)
			delta.MemoryGiB = max(0, delta.MemoryGiB-inst.ProvisionedSpec.MemoryGb)
		}
		deadline := now.Add(10 * time.Minute)
		if r.EndsAt != nil && deadline.After(*r.EndsAt) {
			deadline = *r.EndsAt
		}
		if r.ShortJob && deadline.After(r.EndsAt.Add(-6*time.Minute)) {
			deadline = r.EndsAt.Add(-6 * time.Minute)
		}
		r.Status = "held"
		r.IdleCandidate = ""
		r.HeldAt = &now
		r.Deadline = &deadline
		r.Extra = delta
		r.Reason = "请在截止时间前领取"
		if r.TrainingRunID != 0 {
			r.Reason = "已到号，正在复核自动开机条件"
		}
		if err := saveRequest(db, r); err != nil {
			return err
		}
	}
	if r.TrainingRunID != 0 {
		return dispatchTraining(ctx, db, r, inst)
	}
	// A failed claim advances Version without creating a new hold. Retrying
	// delivery must use the same event until this particular hold ends.
	arrival := fmt.Sprintf("queue:%d:arrival:%d", r.ID, r.Deadline.Unix())
	if err := Notify(ctx, r.OwnerID, "queue", arrival, fmt.Sprintf("实例 #%d · 已到号，请于 %s 前领取", r.InstanceID, r.Deadline.Format(time.RFC3339))); err != nil {
		return err
	}
	if r.AutoStart {
		if err := claimQueue(ctx, r, r.AllowSwitch, true, time.Now().UTC()); err != nil {
			if r.Status == "starting" {
				return err
			}
			r.AutoStart = false
			r.Reason = "需要手动确认，请检查运行任务和开机条件"
			if err := saveRequest(db, r); err != nil {
				return err
			}
			return queueNotice(ctx, *r, "queue", r.Reason)
		}
		return queueNotice(ctx, *r, "queue", "已自动开机")
	}
	return nil
}
