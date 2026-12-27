package instance

import (
	"context"
	"errors"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
)

// A committed claim may have crashed on either side of Docker Stop. Observe
// the engine without ever replaying that side effect against a newer run.
func ReconcileGPURecalls(ctx context.Context) error {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	var rows []model.GPURecall
	if err := db.Where("status = 'pending'").Order("id").Find(&rows).Error; err != nil {
		return err
	}
	byInstance := map[uint][]model.GPURecall{}
	for _, row := range rows {
		byInstance[row.InstanceID] = append(byInstance[row.InstanceID], row)
	}
	result := db.Transaction(expireGPUHolds)
	for _, group := range byInstance {
		_, err := recoverGPURecall(ctx, db, group)
		result = errors.Join(result, err)
	}
	return result
}

func recoverGPURecall(ctx context.Context, db *gorm.DB, rows []model.GPURecall) (bool, error) {
	r := rows[0]
	var inst model.Instance
	if db.Where("node_id = ? AND user_id = ? AND container_id = ?", r.NodeID, r.BorrowerID, r.ContainerID).First(&inst, r.InstanceID).Error != nil {
		return false, errRecall
	}
	node, err := containerNode(ctx, &inst)
	if err != nil {
		return false, err
	}
	cli, err := dockerService.CreateDockerClient(node)
	if err != nil {
		return false, err
	}
	defer cli.Close()
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	info, err := cli.Inspect(check, r.ContainerID)
	if err != nil || info.ID != r.ContainerID || info.State == nil || info.HostConfig == nil || !verifiedSwitchDevices(info.HostConfig.DeviceRequests, inst.GPUDeviceIDs) {
		return false, errRecall
	}
	stopped := switchStopped(info, r.ContainerID)
	if stopped && info.State.StartedAt != "" && info.State.StartedAt != r.Boot {
		return false, errRecall
	}
	if !stopped && !runningTrainingContainer(info, r.ContainerID) {
		return false, errRecall
	}
	state := "running"
	if stopped {
		state = "released"
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := SyncGPUAllocation(tx, inst, tx.NowFunc(), state); err != nil {
			return err
		}
		if err := tx.Model(&inst).Update("container_status", string(info.State.Status)).Error; err != nil {
			return err
		}
		if !stopped {
			for _, row := range rows {
				if err := endRecall(tx, row, tx.NowFunc().UTC(), "failed", "recall", "实例仍在运行，请重新预览"); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil || !stopped {
		return false, err
	}
	return true, holdRecalled(ctx, db, rows)
}
