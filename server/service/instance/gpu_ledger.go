package instance

import (
	"errors"
	"fmt"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type reportIdentity struct {
	OwnerID                   uint
	OwnerSubject, WorkspaceID string
}

// Only use the current binding when creating a new record.
func reportIdentities(db *gorm.DB) *gorm.DB {
	binding := db.Model(&model.ResearchBinding{}).Select("workspace_id").Where("owner_uuid = sys_users.uuid")
	return db.Model(&system.SysUser{}).
		Select("sys_users.id AS owner_id, sys_users.external_sub AS owner_subject, (?) AS workspace_id", binding).
		Where("sys_users.external_sub IS NOT NULL")
}

// SyncGPUAllocation receives server-confirmed transitions. A pending observation
// keeps the original interval open until confirmation, including across restarts.
func SyncGPUAllocation(db *gorm.DB, inst model.Instance, at time.Time, state string) error {
	if inst.ID == 0 || at.IsZero() || (state != "running" && state != "pending" && state != "released") {
		return errors.New("invalid GPU transition")
	}
	at = at.UTC()
	changed := false
	err := db.Transaction(func(tx *gorm.DB) error {
		var active []model.GPUAllocation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("instance_id = ? AND released_at IS NULL", inst.ID).Find(&active).Error; err != nil {
			return err
		}
		devices := map[string]bool{}
		var node, owner uint
		if state == "running" {
			if len(inst.GPUDeviceIDs) > 0 {
				if inst.NodeId == nil || inst.UserId == nil || *inst.NodeId <= 0 || *inst.UserId <= 0 {
					return errors.New("missing GPU owner")
				}
				node, owner = uint(*inst.NodeId), uint(*inst.UserId)
			}
			for _, id := range inst.GPUDeviceIDs {
				if id == "" || len(id) > 80 {
					return errors.New("invalid GPU id")
				}
				devices[id] = true
			}
			// Ignore a replay from a prior allocation even after the last card is released.
			var newer int64
			if err := tx.Model(&model.GPUAllocation{}).Where("instance_id = ? AND released_at > ?", inst.ID, at).Count(&newer).Error; err != nil || newer > 0 {
				return err
			}
		}
		for _, a := range active {
			// A delayed release confirmation may correct a pending interval,
			// but must not rewind a newer verified assignment.
			if at.Before(a.ObservedAt) && !(state == "released" && a.Pending && !at.Before(a.StartedAt)) {
				return nil
			}
		}
		for _, a := range active {
			keep := devices[a.Device] && node == a.NodeID && owner == a.OwnerID
			changes := map[string]any{"observed_at": at, "pending": state == "pending"}
			if state != "pending" && !keep {
				changed = true
				changes["released_at"] = at
				changes["active_key"] = nil
			}
			if keep {
				delete(devices, a.Device)
			}
			if err := tx.Model(&a).Updates(changes).Error; err != nil {
				return err
			}
		}
		// Capture only at allocation. Never infer historical scope from a later binding.
		var scope reportIdentity
		if len(devices) > 0 && tx.Migrator().HasTable(&model.ResearchBinding{}) && tx.Migrator().HasTable(&system.SysUser{}) {
			if err := reportIdentities(tx).Where("sys_users.id = ?", owner).Scan(&scope).Error; err != nil {
				return err
			}
		}
		for device := range devices {
			changed = true
			key := fmt.Sprintf("%d/%s", inst.ID, device)
			a := model.GPUAllocation{InstanceID: inst.ID, NodeID: node, OwnerID: owner, Device: device, StartedAt: at, ObservedAt: at, ActiveKey: &key}
			a.OwnerSubject, a.WorkspaceID = scope.OwnerSubject, scope.WorkspaceID
			if err := tx.Create(&a).Error; err != nil {
				return err
			}
			if err := recordSharingAllocation(tx, a); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && changed {
		requestDashboardUpdate()
	}
	return err
}

func saveGPUReading(db *gorm.DB, r model.GPUReading) error {
	r.At = r.At.UTC()
	result := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&r)
	if result.Error != nil || result.RowsAffected != 0 || r.Utilization == nil {
		return result.Error
	}
	// Only fill an explicit gap. A duplicate cannot change a valid reading.
	return db.Model(&model.GPUReading{}).Where("allocation_id = ? AND at = ? AND utilization IS NULL", r.AllocationID, r.At).Updates(map[string]any{"run": r.Run, "utilization": r.Utilization, "memory": r.Memory}).Error
}

func overlapHours(start, end, from, to time.Time) float64 {
	if start.Before(from) {
		start = from
	}
	if end.After(to) {
		end = to
	}
	return max(0, end.Sub(start).Hours())
}

func allocationHours(a model.GPUAllocation, from, to time.Time) float64 {
	end := to
	if a.ReleasedAt != nil {
		end = *a.ReleasedAt
	}
	return overlapHours(a.StartedAt, end, from, to)
}

func RecentCardHours(db *gorm.DB, owner uint, since time.Time) float64 {
	var rows []model.GPUAllocation
	now := time.Now().UTC()
	if db.Where("owner_id = ? AND started_at < ? AND (released_at IS NULL OR released_at > ?)", owner, now, since.UTC()).Find(&rows).Error != nil {
		return 0
	}
	var hours float64
	for _, a := range rows {
		hours += allocationHours(a, since, now)
	}
	return hours
}
