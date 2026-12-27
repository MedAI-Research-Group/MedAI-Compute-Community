package instance

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/audit"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type ShutdownChange struct {
	RunKey    string    `json:"runKey"`
	Revision  string    `json:"revision"`
	At        time.Time `json:"at"`
	Interrupt bool      `json:"interrupt"`
	Cancel    bool      `json:"cancel"`
}

var errPlan = errors.New("实例状态或计划已变化，请刷新并核对本次运行")

func shutdownRun(ctx context.Context, inst model.Instance, node *computenode.ComputeNode) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cli, err := dockerService.CreateDockerClient(node)
	if err != nil {
		return "", "", errPlan
	}
	defer cli.Close()
	id := value(inst.ContainerId)
	info, err := cli.Inspect(ctx, id)
	if err != nil || id == "" || info.ID != id || info.State == nil || !info.State.Running || info.State.Status != "running" || info.State.Paused || info.State.Restarting || info.State.Pid <= 0 || info.State.StartedAt == "" {
		return "", "", errPlan
	}
	run := info.State.StartedAt
	return shutdownKey(inst, node.ID, run), run, nil
}

func shutdownKey(inst model.Instance, node uint, boot string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%d/%s/%s", inst.ID, value(inst.UserId), node, value(inst.ContainerId), boot))))
}

// Serialize edits with start, stop, resource conversion and cron. A client
// must echo both the running generation and the plan revision it viewed.
func CurrentShutdownPlan(ctx context.Context, id, owner uint, change *ShutdownChange) (model.ShutdownPlan, error) {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	var inst model.Instance
	var p model.ShutdownPlan
	if owner == 0 || id == 0 || db.Where("user_id = ?", owner).First(&inst, id).Error != nil {
		return p, errPlan
	}
	if db.Where("instance_id = ? AND owner_id = ?", id, owner).Find(&p).Error != nil {
		return p, errPlan
	}
	restoreShortDeadline(&p)
	// Cancellation must remain available during an outage.
	if change != nil && change.Cancel {
		if p.HardDeadline != nil {
			return p, errors.New("短任务的强制关机计划不能取消")
		}
		if p.Status != "pending" || change.Revision != p.Revision || change.RunKey != p.RunKey {
			return p, errPlan
		}
		p.Status, p.Reason, p.Revision = "cancelled", "已取消", uuid.NewString()
		return p, saveShutdown(db, p)
	}
	node, err := containerNode(ctx, &inst)
	if err != nil {
		return p, errPlan
	}
	key, _, err := shutdownRun(ctx, inst, node)
	if err != nil || value(inst.ContainerStatus) != "running" {
		if change == nil && p.Status == "pending" {
			p.Reason = "暂时无法核实运行，请稍后重试"
			return p, nil
		}
		return p, errPlan
	}
	if p.RunKey != key {
		p = model.ShutdownPlan{InstanceID: id, OwnerID: owner, RunKey: key, Status: "none"}
	}
	if change == nil {
		return p, nil
	}
	if change.RunKey != key || change.Revision != p.Revision {
		return p, errPlan
	}
	if !change.At.After(time.Now()) || change.At.Year() > 9999 {
		return p, errors.New("请选择未来的关机时间")
	}
	if p.Status == "pending" && p.HardDeadline != nil && (!change.Interrupt || change.At.After(*p.HardDeadline)) {
		return p, errors.New("短任务须允许中断，且不得晚于原定截止时间")
	}
	p.At, p.Interrupt, p.Revision, p.Reminded, p.Status, p.Reason = change.At.UTC(), change.Interrupt, uuid.NewString(), false, "pending", ""
	return p, saveShutdown(db, p)
}

// Recognize short jobs admitted before the deadline column existed.
func restoreShortDeadline(p *model.ShutdownPlan) {
	if p.Status == "pending" && p.HardDeadline == nil && p.Reason == "短任务已同意到点关机" {
		deadline := p.At
		p.HardDeadline = &deadline
	}
}

func saveShutdown(db *gorm.DB, p model.ShutdownPlan) error {
	if db.Save(&p).Error != nil {
		return errPlan
	}
	return nil
}

func RunShutdownPlans(ctx context.Context, clock func() time.Time) error {
	var plans []model.ShutdownPlan
	if err := global.GVA_DB.WithContext(ctx).Where("status IN ?", []string{"pending", "executing"}).Find(&plans).Error; err != nil {
		return err
	}
	var result error
	for _, plan := range plans {
		if ctx.Err() != nil {
			return errors.Join(result, ctx.Err())
		}
		provisionMu.Lock()
		err := runShutdown(ctx, clock, plan)
		provisionMu.Unlock()
		result = errors.Join(result, err)
	}
	return result
}

func runShutdown(ctx context.Context, clock func() time.Time, expected model.ShutdownPlan) error {
	db := global.GVA_DB.WithContext(ctx)
	var p model.ShutdownPlan
	if err := db.Where("instance_id = ? AND revision = ? AND status = ?", expected.InstanceID, expected.Revision, expected.Status).Find(&p).Error; err != nil || p.InstanceID == 0 {
		return err
	}
	restoreShortDeadline(&p)
	notify := func(kind, msg string) error {
		return Notify(ctx, p.OwnerID, "timer", p.Revision+"-"+kind, fmt.Sprintf("实例 #%d · %s", p.InstanceID, msg))
	}
	finish := func(status, code, msg string) error {
		p.Status, p.Reason = status, msg
		result := "denied"
		if status == "stopped" {
			result = "success"
		} else if status == "failed" {
			result = "failure"
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Save(&p).Error; err != nil {
				return err
			}
			return audit.RecordSystemTx(tx, system.ComputeEvent{Action: "shutdown.execute", Policy: "shutdown.v1", Target: fmt.Sprintf("instance/%d", p.InstanceID), InstanceID: p.InstanceID, OwnerID: p.OwnerID, Result: result, Reason: code})
		}); err != nil {
			return err
		}
		return notify(code, msg)
	}
	var inst model.Instance
	err := db.First(&inst, p.InstanceID).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err != nil || uint(value(inst.UserId)) != p.OwnerID {
		return finish("expired", "owner_changed", "实例已变更，定时关机已失效")
	}
	if p.Status == "executing" {
		// Never repeat a Docker call after a crash between claim and verification.
		if computeReleased(value(inst.ContainerStatus)) {
			return finish("stopped", "recovered_stopped", "已核实实例停止")
		}
		return finish("failed", "unverified", "上次定时关机结果未确认，请检查实例，计划不会重复执行")
	}
	var user system.SysUser
	if err := db.First(&user, p.OwnerID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if !user.ComputeAccessEnabled() || user.AuthorityId != system.MedAIMemberAuthority || user.ComputeRole != "member" || user.SessionVersion == 0 {
		return finish("expired", "access_changed", "账号授权无法核实，定时关机已取消")
	}
	if computeReleased(value(inst.ContainerStatus)) {
		return finish("expired", "stopped_early", "实例已停止，计划失效")
	}
	now := clock()
	if now.Before(p.At.Add(-5 * time.Minute)) {
		return nil
	}
	node, err := containerNode(ctx, &inst)
	var key, run string
	if err == nil {
		key, run, err = shutdownRun(ctx, inst, node)
	}
	if err == nil && key != p.RunKey {
		return finish("expired", "run_changed", "运行批次已变化，原定时关机已失效")
	}
	postpone := func(code, msg string) error {
		if p.HardDeadline != nil && !clock().Before(*p.HardDeadline) {
			// Keep the deadline intact and retry identity verification next tick.
			return errors.New(msg)
		}
		p.At, p.Revision, p.Reminded = clock().UTC().Add(10*time.Minute), uuid.NewString(), false
		if p.HardDeadline != nil && p.At.After(*p.HardDeadline) {
			p.At = *p.HardDeadline
		}
		return finish("pending", code, msg+"，关机延期至 "+planTime(p.At))
	}
	if err != nil || value(inst.ContainerStatus) != "running" {
		if now.Before(p.At) {
			return nil
		}
		return postpone("unknown_state", "无法核实实例身份或状态")
	}
	due := p.HardDeadline != nil && !now.Before(*p.HardDeadline)
	if due && !p.Reminded {
		p.Reminded = true
		if err := saveShutdown(db, p); err != nil {
			return err
		}
	}
	if !p.Reminded {
		if !now.Before(p.At) {
			return postpone("late_reminder", "错过提前提醒")
		}
		msg := "活跃任务将延期"
		if p.Interrupt {
			msg = "已允许中断任务，请及时保存"
		}
		if err := notify("reminder", "预计 "+planTime(p.At)+" 关机，"+msg); err != nil {
			return err
		}
		p.Reminded = true
		return saveShutdown(db, p)
	}
	if now.Before(p.At) {
		return nil
	}
	if !due && now.Sub(p.At) > 2*time.Minute {
		return postpone("delayed", "巡检延迟，重新提醒")
	}
	if !p.Interrupt {
		spec, err := storedInstanceSpec(db, inst)
		if err != nil {
			return postpone("unknown_spec", "无法核对规格")
		}
		stats, err := dockerService.GetContainerStats(ctx, node, value(inst.ContainerId), spec.GpuCount > 0)
		if err != nil {
			return postpone("missing", "采样失败")
		}
		sample := SampleActivity(ctx, node, value(inst.ContainerId), spec.GpuCount, stats)
		sample.At = clock()
		if sample.Run != run || RecordActivity(ctx, inst, sample) != nil {
			return postpone("missing", "缺少本轮活动记录")
		}
	}
	if latest, _, err := shutdownRun(ctx, inst, node); err != nil || latest != key {
		return postpone("unknown_run", "无法再次核实运行批次")
	}
	checked := clock()
	if checked.Before(p.At) || !due && checked.Sub(p.At) > 2*time.Minute {
		return postpone("delayed", "复核时间超出计划范围")
	}
	if err := claimShutdown(db, inst, &p, checked, run); err != nil {
		if errors.Is(err, errPlan) {
			return postpone("busy", "发现活动、任务或采样不完整")
		}
		return err
	}
	stopping := "stopping"
	inst.ContainerStatus = &stopping
	if finishContainerState(ctx, &inst, node, "stop", "exited") != nil {
		return finish("failed", "stop_unverified", "定时关机结果未确认，请核查实例与额度")
	}
	return finish("stopped", "verified", "已确认定时关机，保留环境与工作目录")
}

func planTime(t time.Time) string {
	return t.In(time.FixedZone("UTC+8", 8*3600)).Format("2006-01-02 15:04:05 MST")
}

func claimShutdown(db *gorm.DB, inst model.Instance, p *model.ShutdownPlan, now time.Time, run string) error {
	activityMu.Lock()
	defer activityMu.Unlock()
	return db.Transaction(func(tx *gorm.DB) error {
		if !p.Interrupt {
			a, err := activityFor(tx, inst)
			if err != nil {
				return err
			}
			if sessions[inst.ID] > 0 || !shutdownQuiet(a, now, run) {
				return errPlan
			}
		}
		return commitShutdown(tx, inst, *p, now)
	})
}
