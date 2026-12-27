package instance

import (
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
)

func releaseGPUHolds(db *gorm.DB, actor uint, in GPURecallInput) error {
	return db.Transaction(func(tx *gorm.DB) error {
		now := tx.NowFunc().UTC()
		owners, holds, err := gpuSharingRows(tx, in.NodeID, now)
		if err != nil {
			return errRecall
		}
		for _, device := range in.Devices {
			row := holds[device]
			if owners[device].OwnerID != actor || row.OwnerID != actor || row.Status != "held" {
				return errRecall
			}
			if err := endRecall(tx, row, now, recallReleased, "提前解除预留"); err != nil {
				return errRecall
			}
		}
		return nil
	})
}

type recallOutcome string

const (
	recallReleased recallOutcome = "released"
	recallExpired  recallOutcome = "expired"
	recallFailed   recallOutcome = "failed"
)

func endRecall(tx *gorm.DB, row model.GPURecall, now time.Time, status recallOutcome, result string) error {
	var action string
	switch status {
	case recallReleased:
		action = "release"
	case recallExpired:
		action = "expire"
	case recallFailed:
		action = "recall"
	default:
		return errRecall
	}
	update := tx.Model(&row).Where("status = ?", row.Status).Updates(map[string]any{"active_key": nil, "status": status, "finished_at": now})
	if update.Error != nil || update.RowsAffected != 1 {
		return errRecall
	}
	return recordGPUSharing(tx, row.OwnerID, row.NodeID, row.UUID, row.InstanceID, action, result)
}
func expireGPUHolds(tx *gorm.DB) error {
	now := tx.NowFunc().UTC()
	var expired []model.GPURecall
	if err := tx.Where("status = 'held' AND expires_at <= ?", now).Find(&expired).Error; err != nil {
		return err
	}
	for _, row := range expired {
		if err := endRecall(tx, row, now, recallExpired, "预留到期"); err != nil {
			return err
		}
	}
	return nil
}
