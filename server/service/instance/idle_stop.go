package instance

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/audit"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

type IdleTarget struct {
	InstanceID uint   `json:"instanceId"`
	Round      string `json:"round"`
}

type IdleOutcome struct {
	InstanceID uint   `json:"instanceId"`
	Status     string `json:"status"`
	Reason     string `json:"reason"`
	owner      uint
	release    bool
	code       string
}

func (o IdleOutcome) Event() system.ComputeEvent {
	result := "success"
	if o.Status == "skipped" {
		result = "denied"
	} else if o.Status == "failed" {
		result = "failure"
	}
	action := "idle.stop"
	if o.release {
		action = "idle.release"
	}
	return system.ComputeEvent{Action: action, InstanceID: o.InstanceID, OwnerID: o.owner, Target: fmt.Sprintf("instance/%d", o.InstanceID), Result: result, Reason: o.code}
}

// RunIdleStops is called after a complete sampling pass. A delayed batch
// must still meet the freshness and policy conditions at each decision.
func RunIdleStops(ctx context.Context, clock func() time.Time) error {
	policy, err := idlePolicy(global.GVA_DB.WithContext(ctx))
	if err != nil || !policy.AutoStop && !policy.AutoRelease {
		return err
	}
	now := clock()
	p, rows, err := IdleReports(ctx, 0, now)
	if err != nil || !p.AutoStop && !p.AutoRelease {
		return err
	}
	requestID := uuid.NewString()
	for _, row := range rows {
		if row.StopAt == nil || now.Before(*row.StopAt) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		outcome := stopIdle(ctx, idleReview{IdleTarget: IdleTarget{row.InstanceID, row.Round}, automatic: true, clock: clock, release: row.Release})
		event := outcome.Event()
		event.Policy, event.RequestID = "idle.v1", requestID
		if err := audit.RecordSystem(event); err != nil {
			return err
		}
	}
	return nil
}

type idleReview struct {
	IdleTarget
	owner     uint
	release   bool
	automatic bool
	clock     func() time.Time
}

func StopIdle(ctx context.Context, t IdleTarget) IdleOutcome {
	return stopIdle(ctx, idleReview{IdleTarget: t, clock: time.Now})
}

func MemberIdle(ctx context.Context, t IdleTarget, owner uint, release bool) IdleOutcome {
	return stopIdle(ctx, idleReview{IdleTarget: t, clock: time.Now, owner: owner, release: release})
}

func stopIdle(ctx context.Context, t idleReview) IdleOutcome {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	var inst model.Instance
	out := IdleOutcome{InstanceID: t.InstanceID, release: t.release}
	result := func(status, code, reason string) IdleOutcome {
		out.Status, out.code, out.Reason = status, code, reason
		return out
	}
	if t.InstanceID == 0 || db.First(&inst, t.InstanceID).Error != nil {
		return result("skipped", "missing_instance", "实例不存在或无法核实")
	}
	if t.owner != 0 && int64(t.owner) != value(inst.UserId) {
		return result("skipped", "missing_instance", "实例不存在或无法核实")
	}
	out.owner = uint(value(inst.UserId))
	r, err := currentIdleTarget(db, inst, t, t.clock())
	if err != nil || r.Round == "" {
		return result("skipped", "notice_invalid", "提醒已失效、已豁免或状态不明")
	}
	defer func() {
		if err := Notify(context.WithoutCancel(ctx), out.owner, "idle", t.Round+"-"+out.code, fmt.Sprintf("实例 #%d 闲置复核 · %s", inst.ID, out.Reason)); err != nil {
			global.GVA_LOG.Warn("闲置复核结果通知失败", zap.Uint("instance", inst.ID), zap.Error(err))
		}
	}()
	node, err := containerNode(ctx, &inst)
	spec, specErr := storedInstanceSpec(db, inst)
	if err != nil || specErr != nil || t.release && spec.GpuCount <= 0 {
		return result("skipped", "unknown_spec", "无法核实节点或规格")
	}
	state, devices, err := reconcileState(ctx, &inst, node)
	if err != nil || state != "running" || int64(len(devices)) != spec.GpuCount || !slices.Equal(devices, inst.GPUDeviceIDs) {
		return result("skipped", "unknown_state", "运行状态或设备分配无法确认")
	}
	cid := value(inst.ContainerId)
	stats, err := dockerService.GetContainerStats(ctx, node, cid, spec.GpuCount > 0)
	if err != nil {
		stats = nil
	}
	sample := SampleActivity(ctx, node, cid, spec.GpuCount, stats)
	sample.At = t.clock()
	review, err := ReviewIdle(ctx, inst, t.Round, sample)
	if err != nil || review.Round == "" {
		return result("skipped", "activity_changed", "检测到活动、任务、采样中断或提醒已取消")
	}
	if _, run, err := shutdownRun(ctx, inst, node); err != nil || run != sample.Run {
		return result("skipped", "run_changed", "无法再次确认运行批次")
	}
	claimed, err := claimIdleStop(db, inst, t)
	if err != nil {
		return result("failed", "review_failed", "复核失败，未执行停机")
	}
	if !claimed {
		return result("skipped", "notice_invalid", "复核期间提醒、策略或状态已变化")
	}
	if t.release {
		if err := SwitchSpecLocked(ctx, inst.ID, 0, true); err != nil {
			return result("failed", "switch_unverified", "无法确认安全切换，未执行整机停机，请核查实例与 GPU 分配")
		}
		return result("released", "gpu_returned", "已归还 GPU，切回无卡开发")
	}
	stopping := "stopping"
	inst.ContainerStatus = &stopping
	if finishContainerState(ctx, &inst, node, "stop", "exited") != nil {
		return result("failed", "stop_unverified", "停机失败或结果未确认，请核实运行状态与预留")
	}
	return result("stopped", "idle_confirmed", "已确认停止，保留环境和工作目录")
}

func currentIdleTarget(db *gorm.DB, inst model.Instance, t idleReview, now time.Time) (IdleReport, error) {
	activityMu.Lock()
	defer activityMu.Unlock()
	return eligibleIdle(db, inst, t, now)
}

// Caller holds activityMu. A stale page cannot act on a newer notice.
func eligibleIdle(db *gorm.DB, inst model.Instance, t idleReview, now time.Time) (IdleReport, error) {
	p, err := idlePolicy(db)
	if err != nil || slices.Contains(p.ExemptIDs, inst.ID) {
		return IdleReport{}, err
	}
	r, err := currentReport(db, inst, now)
	if err != nil || r.Round == "" || r.Round != t.Round || r.NotifiedAt == nil || now.Before(*r.NotifiedAt) {
		return IdleReport{}, err
	}
	if t.automatic && (t.release && !p.AutoRelease || !t.release && !p.AutoStop || now.Before(r.NotifiedAt.Add(time.Duration(p.GraceMinutes)*time.Minute))) {
		return IdleReport{}, nil
	}
	return r, nil
}

// Consume the notice and enter the normal stopping state atomically.
// Never hold the activity lock over a Docker call.
func claimIdleStop(db *gorm.DB, inst model.Instance, t idleReview) (bool, error) {
	activityMu.Lock()
	defer activityMu.Unlock()
	claimed := false
	err := db.Transaction(func(tx *gorm.DB) error {
		r, err := eligibleIdle(tx, inst, t, t.clock())
		if err != nil || r.Round == "" {
			return err
		}
		if t.release {
			var count int64
			if err := runningInstance(tx, inst).Count(&count).Error; err != nil || count != 1 {
				return err
			}
		} else {
			if err := markStopping(tx, inst); err != nil {
				return err
			}
		}
		claimed = true
		clearRound(&r.Activity, "已提交闲置复核操作")
		return tx.Save(&r.Activity).Error
	})
	return claimed, err
}
