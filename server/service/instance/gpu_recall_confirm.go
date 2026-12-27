package instance

import (
	"context"
	"fmt"
	"slices"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
)

func confirmRecall(ctx context.Context, db *gorm.DB, actor uint, in GPURecallInput) (GPURecallResult, error) {
	p, ok := recallPreviews[actor]
	if !ok || p.Token != in.Token || p.node != in.NodeID || !slices.Equal(in.Devices, p.devices) || !db.NowFunc().Before(p.expires) {
		return GPURecallResult{}, errRecall
	}
	delete(recallPreviews, actor)
	for i, prior := range p.Instances {
		current, inst, node, err := recallRun(ctx, db, actor, p.node, prior.InstanceID, prior.Selected)
		result := &p.Instances[i].Result
		if err != nil || current.borrower != prior.borrower || current.container != prior.container || current.boot != prior.boot || !slices.Equal(current.Devices, prior.Devices) || !slices.Equal(current.allocations, prior.allocations) || !slices.Equal(current.ownership, prior.ownership) || !db.NowFunc().Before(p.expires) {
			*result = "未关机，归属或运行状态已变化，请重新预览"
			for _, id := range prior.Selected {
				if err := recordGPUSharing(db, actor, p.node, id, prior.InstanceID, "recall", *result); err != nil {
					return GPURecallResult{}, errRecall
				}
			}
			if len(p.Instances) == 1 {
				return GPURecallResult{}, errRecall
			}
			continue
		}
		var pending []model.GPURecall
		err = db.Transaction(func(tx *gorm.DB) error {
			if err := expireGPUHolds(tx); err != nil {
				return err
			}
			if err := markStopping(tx, inst); err != nil {
				return err
			}
			for _, device := range prior.Selected {
				key := fmt.Sprintf("%d/%s", p.node, device)
				r := model.GPURecall{NodeID: p.node, UUID: device, OwnerID: actor, InstanceID: inst.ID, BorrowerID: current.borrower, ContainerID: current.container, Boot: current.boot, Status: "pending", ActiveKey: &key}
				if err := tx.Create(&r).Error; err != nil {
					return err
				}
				if err := recordGPUSharing(tx, actor, p.node, device, inst.ID, "recall", "待核实"); err != nil {
					return err
				}
				pending = append(pending, r)
			}
			return SyncGPUAllocation(tx, inst, tx.NowFunc(), "pending")
		})
		if err != nil {
			*result = "未关机，无法登记收回，请刷新后重试"
			continue
		}
		delete(switchPreviews, inst.ID)

		// Use the normal Docker stop, but only close the ledger after inspecting
		// the exact container and device binding saved by this claim.
		stop, cancel := context.WithTimeout(ctx, 40*time.Second)
		err = dockerService.StopContainer(stop, node, current.container)
		cancel()
		*result = "关机结果待核实，显卡暂不可分配"
		if err != nil {
			continue
		}
		verify, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		held, err := recoverGPURecall(verify, db.WithContext(verify), pending)
		done()
		if err == nil {
			*result = "关机失败，实例仍在运行，请重新预览"
			if held {
				*result = "已关机，所选显卡已为你预留 15 分钟"
			}
		}
	}
	return GPURecallResult{Instances: p.Instances}, nil
}

func holdRecalled(ctx context.Context, db *gorm.DB, rows []model.GPURecall) error {
	now := db.NowFunc().UTC()
	until := now.Add(model.GPURecallWindow)
	r := rows[0]
	msg := fmt.Sprintf("%s，因贡献者收回借用显卡，实例 #%d 已关机。环境与工作目录保留，可重新申请显卡开机并从已保存的检查点继续。", planTime(now), r.InstanceID)
	if err := Notify(ctx, r.BorrowerID, "queue", fmt.Sprintf("gpu-recall/%d", r.ID), msg); err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		for _, row := range rows {
			update := tx.Model(&row).Where("status = 'pending'").Updates(map[string]any{"status": "held", "expires_at": until})
			if update.Error != nil || update.RowsAffected != 1 {
				return errRecall
			}
			if err := recordGPUSharing(tx, row.OwnerID, row.NodeID, row.UUID, row.InstanceID, "recall", "已关机并预留"); err != nil {
				return err
			}
		}
		return nil
	})
}
