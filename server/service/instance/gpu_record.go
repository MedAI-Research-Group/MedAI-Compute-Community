package instance

import (
	"context"
	"os"
	"slices"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
)

// RecordGPUUsage uses the host inventory, never the container's multi-card
// maximum. A failed probe records a gap and cannot release capacity.
func RecordGPUUsage(ctx context.Context, inst model.Instance, s model.ActivitySample) error {
	if len(inst.GPUDeviceIDs) == 0 || inst.ContainerId == nil {
		return nil
	}
	cards := map[string]GPUCard{}
	if s.Run != "" {
		if data, err := gpuFile(os.Getenv("MEDAI_GPU_INVENTORY_FILE"), 20*time.Second); err == nil {
			parsed, _ := parseGPUCards(data)
			for _, card := range parsed {
				if card.State != "unknown" {
					cards[card.UUID] = card
				}
			}
		}
	}
	return global.GVA_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.Instance
		if err := tx.Where("id = ? AND container_id = ?", inst.ID, *inst.ContainerId).Find(&current).Error; err != nil {
			return err
		}
		if current.ID == 0 || !slices.Equal(current.GPUDeviceIDs, inst.GPUDeviceIDs) {
			return nil
		}
		state := "pending"
		if s.Run != "" && current.ContainerStatus != nil && *current.ContainerStatus == "running" {
			state = "running"
		}
		if err := SyncGPUAllocation(tx, current, s.At, state); err != nil {
			return err
		}
		var assignments []model.GPUAllocation
		if err := tx.Where("instance_id = ? AND started_at <= ? AND (released_at IS NULL OR released_at > ?)", inst.ID, s.At.UTC(), s.At.UTC()).Find(&assignments).Error; err != nil {
			return err
		}
		for _, a := range assignments {
			r := model.GPUReading{AllocationID: a.ID, At: s.At, Run: s.Run}
			if c, ok := cards[a.Device]; ok && state == "running" {
				util, mem := float64(c.Utilization), 100*float64(c.UsedMiB)/float64(c.TotalMiB)
				r.Utilization, r.Memory = &util, &mem
			}
			if err := saveGPUReading(tx, r); err != nil {
				return err
			}
		}
		return nil
	})
}
