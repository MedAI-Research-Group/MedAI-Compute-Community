package instance

import (
	"context"
	"os"
	"slices"
	"sync/atomic"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpustatus"
	"go.uber.org/zap"
)

var dashboardGPUs atomic.Pointer[gpustatus.Snapshot]
var dashboardChanges = make(chan struct{}, 1)

func DashboardGPUs() *gpustatus.Snapshot { return dashboardGPUs.Load() }

// Coalesce events from the same handoff. Never probe while the caller holds
// the admission lock or an open ledger transaction.
func requestDashboardUpdate() {
	select {
	case dashboardChanges <- struct{}{}:
	default:
	}
}

// Don't queue behind a handoff or spend the inventory timeout waiting for it.
// This timer is independent of the container reconciliation loop.
func RunDashboardUpdates(ctx context.Context) {
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-dashboardChanges:
		}
		delay := 30 * time.Second
		if ok, err := tryDashboardRefresh(ctx); err != nil {
			global.GVA_LOG.Warn("刷新首页 GPU 分配状态失败", zap.Error(err))
			delay = 5 * time.Second
		} else if !ok {
			delay = 2 * time.Second
		}
		timer.Reset(delay)
	}
}

func tryDashboardRefresh(ctx context.Context) (bool, error) {
	previous := dashboardGPUs.Load()
	if !provisionMu.TryLock() {
		markDashboardUpdating(previous)
		return false, nil
	}
	defer provisionMu.Unlock()
	return true, refreshDashboardLocked(ctx)
}

// Replace only the snapshot we observed. An unlocked retry must never
// overwrite a newer inventory or the devices of an ongoing handoff.
func markDashboardUpdating(previous *gpustatus.Snapshot) {
	if previous == nil || previous.Updating {
		return
	}
	next := *previous
	next.Updating = true
	dashboardGPUs.CompareAndSwap(previous, &next)
}

// Called under provisionMu. The dashboard reads immutable snapshots without
// the lock, including during preflight, layer transfer and rollback.
func dashboardSwitch(node uint, source, target []string) func() {
	next := gpustatus.Snapshot{NodeID: node}
	if current := dashboardGPUs.Load(); current != nil && current.NodeID == node {
		next = *current
	}
	next.Updating = true
	next.Switching = slices.Concat(source, target)
	dashboardGPUs.Store(&next)
	return func() {
		pending := next
		pending.Switching = nil
		dashboardGPUs.Store(&pending)
		requestDashboardUpdate()
	}
}

func RefreshDashboardGPUs(ctx context.Context) error {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	return refreshDashboardLocked(ctx)
}

func (pool *nodeResources) idleSnapshot(node uint, at time.Time) *gpustatus.Snapshot {
	s := &gpustatus.Snapshot{At: at, NodeID: node, Devices: make(map[string]gpustatus.Device), PrivatePools: make(map[uint]bool)}
	for _, row := range pool.owners {
		if row.OwnerID != 0 {
			s.PrivatePools[row.OwnerID] = true
		}
	}
	return s
}

func refreshDashboardLocked(ctx context.Context) error {
	if os.Getenv("MEDAI_GPU_INVENTORY_FILE") == "" {
		dashboardGPUs.Store(nil)
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	nodes, err := gpuInventoryLocked(ctx)
	at := time.Now().UTC()
	if err != nil {
		markDashboardUpdating(dashboardGPUs.Load())
		return err
	}
	var snapshot *gpustatus.Snapshot
	for _, n := range nodes {
		if n.Count == 0 {
			continue
		}
		if snapshot != nil || len(n.Cards) != int(n.Count) {
			dashboardGPUs.Store(nil)
			return nil
		}
		db := global.GVA_DB.WithContext(ctx)
		owners, holds, sharingErr := gpuSharingRows(db, n.ID, at)
		policy, policyErr := idlePolicy(db)
		pool := nodeResources{owners: owners, holds: holds}
		snapshot = pool.idleSnapshot(n.ID, at)
		for _, c := range n.Cards {
			state := c.State
			if state == "external" && c.Probe == "checking" && c.container == "" && !c.Isolated {
				// The collector can see the verifier's own CUDA allocation.
				state = "checking"
			}
			// The dashboard can offer borrowing. Admission checks actual consent.
			requestable := sharingErr == nil && policyErr == nil && n.Reason == "" &&
				!slices.Contains(policy.ExemptIDs, c.instanceID) && pool.idleRequestable(c, true)
			hint := map[string]string{"expired": "显卡验证已过期，等待复验", "unverified": "等待设备验证", "isolated": "设备已隔离", "unhealthy": "设备健康检查异常"}[state]
			snapshot.Devices[c.UUID] = gpustatus.Device{
				ControlKey: gpuChoiceID(c.UUID), RequestsPaused: c.RequestsPaused,
				CanVerify: n.Reason == "" && canVerifyFromDashboard(&c),
				State:     state, InstanceID: c.instanceID, Requestable: requestable,
				NeedsVerification: c.Verification == "expired", UnavailableHint: hint,
				HostReason: c.HostReason, HostUntil: c.HostUntil, HostPhase: c.hostPhase, HostAccount: c.hostAccount,
				Contributed: owners[c.UUID].OwnerID != 0,
			}
		}
	}
	if snapshot != nil {
		err = snapshot.MeasureIdle(global.GVA_DB.WithContext(ctx))
		snapshot.TrackDurations(dashboardGPUs.Load())
	}
	dashboardGPUs.Store(snapshot)
	return err
}
