package instance

import (
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
)

func gpuSharingRows(db *gorm.DB, nodeID uint, now time.Time) (map[string]model.GPUOwnership, map[string]model.GPURecall, error) {
	owners := make(map[string]model.GPUOwnership)
	holds := make(map[string]model.GPURecall)
	var rows []model.GPUOwnership
	if err := db.Where("node_id = ?", nodeID).Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	for _, row := range rows {
		owners[row.UUID] = row
	}
	if len(rows) == 0 {
		return owners, holds, nil
	}
	var recalls []model.GPURecall
	if err := db.Where("node_id = ? AND (status = 'pending' OR (status = 'held' AND expires_at > ?))", nodeID, now.UTC()).Find(&recalls).Error; err != nil {
		return nil, nil, err
	}
	for _, r := range recalls {
		holds[r.UUID] = r
	}
	return owners, holds, nil
}

func recordGPUSharing(db *gorm.DB, actor, nodeID uint, device string, instanceID uint, action, result string) error {
	err := db.Create(&model.GPUSharingEvent{Actor: actor, NodeID: nodeID, UUID: device, InstanceID: instanceID, Action: action, Result: result, CreatedAt: time.Now().UTC()}).Error
	if err == nil {
		requestDashboardUpdate()
	}
	return err
}

// Write the borrow / claim event in the transaction that opens the allocation.
// Periodic observations of an existing allocation must not replay this step.
func recordSharingAllocation(tx *gorm.DB, a model.GPUAllocation) error {
	if !tx.Migrator().HasTable(&model.GPUOwnership{}) {
		return nil
	}
	var card model.GPUOwnership
	if err := tx.Where("node_id = ? AND uuid = ?", a.NodeID, a.Device).Find(&card).Error; err != nil {
		return err
	}
	if card.OwnerID == 0 {
		return nil
	}
	if card.OwnerID != a.OwnerID {
		return recordGPUSharing(tx, a.OwnerID, a.NodeID, a.Device, a.InstanceID, "borrow", "success")
	}
	claim := tx.Model(&model.GPURecall{}).Where("node_id = ? AND uuid = ? AND owner_id = ? AND status = 'held' AND expires_at > ?", a.NodeID, a.Device, a.OwnerID, a.StartedAt.UTC()).
		Updates(map[string]any{"status": "claimed", "active_key": nil, "finished_at": a.StartedAt.UTC()})
	if claim.Error != nil || claim.RowsAffected == 0 {
		return claim.Error
	}
	return recordGPUSharing(tx, a.OwnerID, a.NodeID, a.Device, a.InstanceID, "claim", "success")
}
