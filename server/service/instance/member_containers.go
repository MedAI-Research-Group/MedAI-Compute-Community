package instance

import (
	"context"
	"math"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

type MemberContainer struct {
	ID             uint                        `json:"id"`
	Name           string                      `json:"name"`
	UserID         int64                       `json:"userId"`
	Username       string                      `json:"username"`
	Nickname       string                      `json:"nickname"`
	Node           string                      `json:"node"`
	Status         string                      `json:"status"`
	CanControl     bool                        `json:"canControl"`
	ConfiguredGPUs int64                       `json:"configuredGPUs,omitempty"`
	Reservation    *MemberContainerReservation `json:"reservation"`
	Usage          *MemberContainerUsage       `json:"usage"`
}

type MemberContainerReservation struct {
	CPUCores  int64    `json:"cpuCores"`
	MemoryGiB int64    `json:"memoryGiB"`
	GPUCount  int64    `json:"gpuCount"`
	GPUModel  string   `json:"gpuModel"`
	GPUIds    []string `json:"gpuIds,omitempty"`
	SharedGPU bool     `json:"sharedGPU"`
}

type MemberContainerUsage struct {
	CPUCores    float64   `json:"cpuCores"`
	MemoryBytes int64     `json:"memoryBytes"`
	SampledAt   time.Time `json:"sampledAt"`
}

func (s *InstanceService) MemberContainers(ctx context.Context) ([]MemberContainer, error) {
	db := global.GVA_DB.WithContext(ctx)
	var rows []struct {
		model.Instance
		Username      string
		Nickname      string
		Node          string
		DockerAddress string
	}
	if err := db.Model(&model.Instance{}).
		Select(`instance.*, COALESCE(sys_users.username, '') AS username,
			COALESCE(sys_users.nick_name, '') AS nickname, COALESCE(compute_node.name, '') AS node,
			COALESCE(compute_node.docker_address, '') AS docker_address`).
		Joins("LEFT JOIN sys_users ON sys_users.id = instance.user_id AND sys_users.deleted_at IS NULL").
		Joins("LEFT JOIN compute_node ON compute_node.id = instance.node_id AND compute_node.deleted_at IS NULL").
		Order("instance.id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}

	now := time.Now()
	containers := make([]MemberContainer, 0, len(rows))
	for _, row := range rows {
		containerID := value(row.ContainerId)
		item := MemberContainer{
			ID: row.ID, Name: value(row.Name), UserID: value(row.UserId),
			Username: row.Username, Nickname: row.Nickname, Node: row.Node,
			Status: value(row.ContainerStatus), CanControl: containerID != "" && row.DockerAddress != "",
		}
		spec, specErr := storedInstanceSpec(db, row.Instance)
		if specErr == nil {
			item.ConfiguredGPUs = spec.GpuCount
		}
		if computeReleased(item.Status) {
			item.Reservation = &MemberContainerReservation{}
		} else if specErr == nil {
			item.Reservation = &MemberContainerReservation{
				CPUCores: spec.CpuCores, MemoryGiB: spec.MemoryGb, GPUCount: spec.GpuCount,
				GPUModel: spec.GpuModel, GPUIds: row.GPUDeviceIDs, SharedGPU: spec.SupportMemorySplit,
			}
		}
		if item.CanControl && (item.Status == "running" || item.Status == "paused") {
			item.Usage = recentMemberContainerUsage(row.DockerAddress, containerID, now)
		}
		containers = append(containers, item)
	}
	return containers, nil
}

// The existing collector samples every 30 seconds. Expire samples after missed refreshes.
func recentMemberContainerUsage(address, containerID string, now time.Time) *MemberContainerUsage {
	entry, ok := statsCache.Load(cacheKey(address, containerID))
	if !ok {
		return nil
	}
	sample := entry.(cachedStats)
	stats := sample.stats
	if stats == nil || now.Sub(sample.at) > 75*time.Second || stats.MemoryLimit <= 0 {
		return nil
	}
	cores := stats.CPUUsagePercentRaw / 100
	if math.IsNaN(cores) || math.IsInf(cores, 0) || cores < 0 || stats.MemoryUsage < 0 {
		return nil
	}
	return &MemberContainerUsage{CPUCores: cores, MemoryBytes: stats.MemoryUsage, SampledAt: sample.at}
}
