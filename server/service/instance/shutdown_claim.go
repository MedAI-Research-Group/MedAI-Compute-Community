package instance

import (
	"errors"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
	"time"
)

const maxGap = 55 * time.Second

func shutdownQuiet(a model.Activity, now time.Time, run string) bool {
	n := len(a.History)
	if n < 2 || run == "" {
		return false
	}
	prev, last := a.History[n-2], a.History[n-1]
	if prev.Run != run || last.Run != run || !last.At.After(prev.At) || now.Before(last.At) || now.Sub(last.At) > maxGap || last.At.Sub(prev.At) > maxGap {
		return false
	}
	if prev.IO == nil || last.IO == nil || *last.IO != *prev.IO || a.LastUsed != nil && !a.LastUsed.Before(prev.At) {
		return false
	}
	for _, s := range []model.ActivitySample{prev, last} {
		if s.Sessions != 0 || s.Tasks == nil || *s.Tasks || s.CPU == nil || *s.CPU < 0 || *s.CPU >= 1 {
			return false
		}
		if s.GPUState != "none" && (s.GPUState != "available" || s.GPU == nil || *s.GPU != 0 || s.GPUMemory == nil || *s.GPUMemory != 0) {
			return false
		}
	}
	return prev.GPUState == last.GPUState
}

// Commit the one-shot claim and reserve resources in the same transaction.
func commitShutdown(tx *gorm.DB, inst model.Instance, p model.ShutdownPlan, now time.Time) error {
	if now.Before(p.At) || now.Sub(p.At) > 2*time.Minute && (p.HardDeadline == nil || now.Before(*p.HardDeadline)) {
		return errors.New("已超过关机时间范围")
	}
	update := tx.Model(&model.ShutdownPlan{}).Where("instance_id = ? AND status = ? AND revision = ? AND reminded = ?", inst.ID, "pending", p.Revision, true).Update("status", "executing")
	if update.Error != nil {
		return update.Error
	}
	if update.RowsAffected != 1 {
		return errors.New("计划已更改")
	}
	return markStopping(tx, inst)
}

func runningInstance(tx *gorm.DB, inst model.Instance) *gorm.DB {
	return tx.Model(&model.Instance{}).Where("id = ? AND user_id = ? AND node_id = ? AND container_id = ? AND container_status = ?", inst.ID, inst.UserId, inst.NodeId, inst.ContainerId, "running")
}
func markStopping(tx *gorm.DB, inst model.Instance) error {
	change := runningInstance(tx, inst).Update("container_status", "stopping")
	if change.Error != nil {
		return change.Error
	}
	if change.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}
