package instance

import (
	"context"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpuguard"
)

// MaintenanceContainer is an admin-only projection. Never infer an owner from
// a display name, a short ID, a stale activity record or the other engine.
type MaintenanceContainer struct {
	InstanceID uint                  `json:"instanceId,omitempty"`
	Name       string                `json:"name"`
	Owner      string                `json:"owner"`
	Status     string                `json:"status"`
	Sessions   int                   `json:"sessions"`
	Training   int                   `json:"training"`
	Assigned   int                   `json:"assigned"`
	Usage      *MemberContainerUsage `json:"usage,omitempty"`
}

type maintenanceRow struct {
	ID           uint
	ContainerID  string
	Name         string
	Owner        string
	Training     int
	GPUDeviceIDs []string `gorm:"column:gpu_device_ids;serializer:json"`
}

func MaintenanceContainers(ctx context.Context, active []gpuguard.Container) []MaintenanceContainer {
	var ids []string
	for _, c := range active {
		if c.Engine == "platform" && len(c.ID) == 64 {
			ids = append(ids, c.ID)
		}
	}
	var rows []maintenanceRow
	if len(ids) > 0 {
		err := global.GVA_DB.WithContext(ctx).Table("instance AS i").
			Select(`i.id, i.name, i.container_id, i.gpu_device_ids,
    COALESCE(NULLIF(TRIM(u.nick_name), ''), u.username, '') AS owner,
    (SELECT COUNT(*) FROM training_runs t WHERE t.instance_id = i.id AND t.finished_at IS NULL) AS training`).
			Joins("JOIN compute_node n ON n.id = i.node_id AND n.deleted_at IS NULL AND n.docker_address = ?", localDockerAddress).
			Joins("LEFT JOIN sys_users u ON u.id = i.user_id AND u.deleted_at IS NULL").
			Where("i.deleted_at IS NULL AND i.container_id IN ?", ids).Find(&rows).Error
		if err != nil {
			rows = nil
		}
	}
	return matchMaintenanceContainers(active, rows)
}

func matchMaintenanceContainers(active []gpuguard.Container, rows []maintenanceRow) []MaintenanceContainer {
	matches := make(map[string][]maintenanceRow)
	for _, row := range rows {
		matches[row.ContainerID] = append(matches[row.ContainerID], row)
	}
	out := make([]MaintenanceContainer, 0, len(active))
	now := time.Now()
	for _, c := range active {
		item := MaintenanceContainer{Status: c.Status, Name: "未关联容器", Owner: "归属待核实"}
		if c.Engine == "host" {
			item.Name = "宿主机容器"
		} else if r := matches[c.ID]; c.Engine == "platform" && len(c.ID) == 64 && len(r) == 1 {
			row := r[0]
			item.InstanceID, item.Name = row.ID, row.Name
			if strings.TrimSpace(row.Owner) != "" {
				item.Owner = row.Owner
			}
			item.Training, item.Assigned = row.Training, len(row.GPUDeviceIDs)
			item.Usage = recentMemberContainerUsage(localDockerAddress, c.ID, now)
			activityMu.Lock()
			item.Sessions = sessions[row.ID]
			activityMu.Unlock()
		}
		if item.InstanceID == 0 && len(c.ID) >= 12 {
			item.Name += " · " + c.ID[:12]
		}
		out = append(out, item)
	}
	return out
}
