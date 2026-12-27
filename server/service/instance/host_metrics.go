package instance

import (
	"context"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"gorm.io/gorm"
)

type RecentInstance struct {
	ID     uint   `json:"id"`
	Name   string `json:"name"`
	Image  string `json:"image"`
	Spec   string `json:"spec"`
	Status string `json:"status"`
}

type InstanceOverview struct {
	Scope        string           `json:"scope"`
	TotalCount   int64            `json:"totalCount"`
	RunningCount int64            `json:"runningCount"`
	StoppedCount int64            `json:"stoppedCount"`
	Recent       []RecentInstance `json:"recent"`
}

func (s *InstanceService) HostOverview(ctx context.Context, userID, authorityID uint) (InstanceOverview, error) {
	var result InstanceOverview
	var counts struct {
		TotalCount   int64
		RunningCount int64
		StoppedCount int64
	}
	err := global.GVA_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		owned := tx.Model(&model.Instance{})
		if authorityID != system.MedAIAdminAuthority {
			owned = owned.Where("instance.user_id = ?", userID)
		}
		if err := owned.Session(&gorm.Session{}).Select(
			"COUNT(*) AS total_count, " +
				"COUNT(CASE WHEN container_status = 'running' THEN 1 END) AS running_count, " +
				"COUNT(CASE WHEN container_status IN ('stopped', 'exited', 'dead') THEN 1 END) AS stopped_count",
		).Scan(&counts).Error; err != nil {
			return err
		}
		var rows []struct {
			model.Instance
			Image string
		}
		if err := owned.Select("instance.*, COALESCE(image_registry.address, '') AS image").
			Joins("LEFT JOIN image_registry ON image_registry.id = instance.image_id").
			Order("instance.created_at DESC, instance.id DESC").Limit(6).Find(&rows).Error; err != nil {
			return err
		}
		result.Recent = make([]RecentInstance, 0, len(rows))
		for _, row := range rows {
			recent := RecentInstance{ID: row.ID, Name: value(row.Name), Image: row.Image, Status: value(row.ContainerStatus)}
			if spec, err := storedInstanceSpec(tx, row.Instance); err == nil {
				recent.Spec = spec.label()
			}
			result.Recent = append(result.Recent, recent)
		}
		return nil
	})
	result.Scope = "self"
	if authorityID == system.MedAIAdminAuthority {
		result.Scope = "all"
	}
	result.TotalCount = counts.TotalCount
	result.RunningCount = counts.RunningCount
	result.StoppedCount = counts.StoppedCount
	if result.Recent == nil {
		result.Recent = make([]RecentInstance, 0)
	}
	return result, err
}
