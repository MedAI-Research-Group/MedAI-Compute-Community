package instance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
)

const (
	hostInitial = 120 * time.Minute
	hostIdle    = 60 * time.Minute
	hostReview  = "等待归还 · 正在复核实例和显卡"
)

func applyHostHolds(db *gorm.DB, nodes map[int64]*nodeResources) error {
	if os.Getenv("MEDAI_HOST_GPU_SOCKET") == "" {
		return nil
	}
	var holds []model.HostGPUHold
	if err := db.Find(&holds).Error; err != nil {
		return err
	}
	for _, h := range holds {
		r := nodes[int64(h.NodeID)]
		if r == nil {
			continue
		}
		c := r.card(h.UUID)
		if c == nil {
			continue
		}
		c.HostReason, c.HostUntil = h.Reason, h.Until
		c.hostPhase, c.hostAccount = h.Phase, h.Account
		if h.Phase != "pending" && time.Since(h.SampledAt) > maxGap {
			c.hostPhase = "stale"
			c.HostReason, c.HostUntil = "预留中 · 等待恢复显卡监测", time.Time{}
		} else if h.Phase == "running" && h.Reason == "显卡仍有活动 · 等待确认闲置" {
			c.hostPhase = "busy"
		}
		// Old bindings remain visible while waiting. Even the original owner
		// cannot rebind the UUID through an exclusion, preview or explicit choice.
		if c.State != "allocated" {
			c.State, c.Reason = "reserved", c.HostReason
		}
	}
	return nil
}

func activateHostHold(h *model.HostGPUHold, now time.Time) {
	h.Phase, h.Reason = "waiting", "显卡已归还 · 等待优先使用"
	h.Until, h.SampledAt = now.Add(hostInitial), now
}

// Missed samples cannot count as continuous idle. Only the designated host
// UID starts training. Other activity is never evidence that a card is free.
func observeHostHold(h *model.HostGPUHold, now time.Time, sample string) bool {
	if h.Phase == "pending" || !now.After(h.SampledAt) {
		return false
	}
	gap := now.Sub(h.SampledAt) > maxGap
	switch sample {
	case "active":
		h.Phase, h.Reason, h.Until = "running", "优先用户训练中 · 暂不倒计时", time.Time{}
	case "free":
		if h.Phase == "running" || (h.Phase == "idle" && gap) {
			h.Phase, h.Reason, h.Until = "idle", "训练已结束 · 闲置保留", now.Add(hostIdle)
		}
		if !h.Until.IsZero() && !now.Before(h.Until) {
			return true
		}
	case "busy":
		if h.Phase != "waiting" {
			h.Phase, h.Reason, h.Until = "running", "显卡仍有活动 · 等待确认闲置", time.Time{}
		} else if !now.Before(h.Until) {
			return true
		}
	default:
		return false
	}
	h.SampledAt = now
	return false
}

func recordHostEvent(tx *gorm.DB, h model.HostGPUHold, action string) error {
	err := tx.Create(&model.GPUSharingEvent{HostAccount: h.Account, NodeID: h.NodeID, UUID: h.UUID, InstanceID: h.InstanceID, Action: action, Result: "success", CreatedAt: time.Now().UTC()}).Error
	if err == nil {
		requestDashboardUpdate()
	}
	return err
}

func hostClaimCurrent(tx *gorm.DB, h model.HostGPUHold) bool {
	var n int64
	return tx.Model(&model.HostGPUHold{}).Where("uuid = ? AND phase = ? AND container_id = ? AND run = ? AND created_at = ?", h.UUID, "pending", h.ContainerID, h.Run, h.CreatedAt).Count(&n).Error == nil && n == 1
}

func publishHostReturn(tx *gorm.DB, h model.HostGPUHold, next *model.Instance) error {
	if next.ID != h.InstanceID || len(next.GPUDeviceIDs) != 0 || !hostClaimCurrent(tx, h) {
		return errSwitchChanged
	}
	now := time.Now().UTC()
	if err := SyncGPUAllocation(tx, *next, now, "released"); err != nil {
		return err
	}
	var group []model.HostGPUHold
	if err := tx.Where("instance_id = ? AND container_id = ? AND run = ? AND phase = ?", h.InstanceID, h.ContainerID, h.Run, "pending").Find(&group).Error; err != nil {
		return err
	}
	for _, item := range group {
		activateHostHold(&item, now)
		if err := tx.Save(&item).Error; err != nil {
			return err
		}
		if err := recordHostEvent(tx, item, "host_return"); err != nil {
			return err
		}
	}
	return notifyTx(tx, uint(value(next.UserId)), "idle", fmt.Sprintf("host-return:%d:%d", h.InstanceID, h.CreatedAt.UnixNano()), fmt.Sprintf("实例 #%d 的显卡任务结束，经安全复核已切回无卡模式。环境和工作目录已保留。", next.ID), true, 0)
}

func startHostClaim(ctx context.Context, db *gorm.DB, in hostCommand) error {
	var nodes []computenode.ComputeNode
	if err := db.Where("docker_address = ? AND gpu_count > 0", localDockerAddress).Find(&nodes).Error; err != nil || len(nodes) != 1 {
		return errSwitchChanged
	}
	node := nodes[0]
	pools, err := resourcesBeforeQueue(ctx, nodes, 0)
	if err != nil {
		return err
	}
	r := pools[int64(node.ID)]
	if r == nil || r.gpuUnavailable {
		return errSwitchBusy
	}
	h := model.HostGPUHold{Account: in.Account, NodeID: node.ID, ContainerID: in.Container, Phase: "pending", Reason: hostReview, CreatedAt: time.Now().UTC()}
	if in.Container != "" {
		var inst model.Instance
		if db.Where("node_id = ? AND container_id = ?", node.ID, in.Container).First(&inst).Error != nil {
			return errSwitchChanged
		}
		_, run, err := shutdownRun(ctx, inst, &node)
		started, parseErr := time.Parse(time.RFC3339Nano, run)
		if err != nil || parseErr != nil || started.After(time.UnixMilli(in.Before)) {
			return errSwitchChanged
		}
		h.InstanceID, h.Run = inst.ID, run
	}
	return db.Transaction(func(tx *gorm.DB) error {
		for _, id := range in.Devices {
			c := r.card(id)
			if c == nil || c.container != in.Container || c.instanceID != h.InstanceID || c.Probe == "checking" || c.Isolated {
				return errSwitchChanged
			}
			if c.HostReason != "" {
				continue
			}
			if h.InstanceID == 0 && (c.State == "reserved" || c.State == "allocated" || c.State == "held") {
				return errSwitchChanged
			}
			row := h
			row.UUID = id
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			if err := recordHostEvent(tx, row, "host_request"); err != nil {
				return err
			}
		}
		return nil
	})
}

// Caller holds provisionMu. Never follow a container into a new boot or
// transfer a request to a later occupant. No fallback to a full shutdown.
func reviewHostClaim(ctx context.Context, db *gorm.DB, h model.HostGPUHold, sample string) error {
	if !hostClaimCurrent(db, h) {
		return nil
	}
	wait := func(reason string) error {
		if h.Reason == reason {
			return nil
		}
		requestDashboardUpdate()
		return db.Model(&h).Update("reason", reason).Error
	}
	var inst model.Instance
	if h.InstanceID != 0 {
		err := db.First(&inst, h.InstanceID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	if h.InstanceID == 0 || value(inst.ContainerId) != h.ContainerID || computeReleased(value(inst.ContainerStatus)) {
		// Voluntary release or a host-only task. Verify the live Docker binding,
		// including after a restart between handoff and acknowledgement.
		var node computenode.ComputeNode
		if err := db.First(&node, h.NodeID).Error; err != nil {
			return err
		}
		pools, err := resourcesBeforeQueue(ctx, []computenode.ComputeNode{node}, 0)
		if err != nil {
			return err
		}
		r := pools[int64(node.ID)]
		c := r.card(h.UUID)
		if r.gpuUnavailable || c == nil {
			return wait("等待归还 · 无法核实设备")
		}
		if c.container != "" || c.instanceID != 0 || c.State == "allocated" {
			return endHostHold(db, h, "host_changed")
		}
		if h.InstanceID != 0 && checkSwitchSettled(ctx, h.InstanceID) != nil {
			return wait("等待归还 · 实例正在切换")
		}
		if sample != "free" && sample != "active" {
			return wait("等待归还 · 仍有其他显卡任务")
		}
		activateHostHold(&h, time.Now().UTC())
		if sample == "active" {
			observeHostHold(&h, time.Now().UTC(), "active")
		}
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Save(&h).Error; err != nil {
				return err
			}
			return recordHostEvent(tx, h, "host_return")
		})
	}
	if !slices.Contains(inst.GPUDeviceIDs, h.UUID) || value(inst.NodeId) != int64(h.NodeID) {
		return endHostHold(db, h, "host_changed")
	}
	node, err := containerNode(ctx, &inst)
	if err != nil {
		return err
	}
	_, run, err := shutdownRun(ctx, inst, node)
	if err != nil {
		return wait("等待归还 · 实例状态待核实")
	}
	if run != h.Run {
		return endHostHold(db, h, "host_changed")
	}
	if sample != "free" || !demandGPUsQuiet(inst.GPUDeviceIDs) {
		return wait("等待归还 · 实例仍有显卡活动或显存占用")
	}
	d := &demandReview{idleCandidate: idleCandidate{source: inst, run: run}, host: &h, needed: func() bool { return hostClaimCurrent(db, h) }}
	ctx = context.WithValue(ctx, demandStorageCheck{}, inst.ID)
	err = switchSpecLocked(ctx, inst.ID, 0, true, switchHold{demand: d})
	if err == nil {
		return nil
	}
	if errors.Is(err, errSwitchBusy) {
		return wait("等待归还 · 任务、会话或近期活动尚未排除")
	}
	return wait("等待归还 · 无法确认安全切换，将重新复核")
}

func endHostHold(db *gorm.DB, h model.HostGPUHold, action string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Delete(&h).Error; err != nil {
			return err
		}
		return recordHostEvent(tx, h, action)
	})
}
