package instance

import (
	"context"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpustatus"
)

var dashboardGPUs atomic.Pointer[gpustatus.Snapshot]
var dashboardChanges = make(chan struct{}, 1)
var dashboardProbe sync.Mutex

func DashboardGPUs() *gpustatus.Snapshot { return dashboardGPUs.Load() }

// Coalesce events from the same handoff. Never probe while the caller holds
// the admission lock or an open ledger transaction.
func requestDashboardUpdate() {
	select {
	case dashboardChanges <- struct{}{}:
	default:
	}
}

func RunDashboardUpdates(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-dashboardChanges:
			// The periodic health check retries and logs failed probes.
			_ = RefreshDashboardGPUs(ctx)
		}
	}
}

// Serialize periodic and event-driven updates so an older observation
// cannot overwrite a newer one.
// A failed or ambiguous probe must not advertise capacity.
func RefreshDashboardGPUs(ctx context.Context) error {
	dashboardProbe.Lock()
	defer dashboardProbe.Unlock()
	if os.Getenv("MEDAI_GPU_INVENTORY_FILE") == "" {
		dashboardGPUs.Store(nil)
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	nodes, err := GPUInventory(ctx)
	at := time.Now().UTC()
	if err != nil {
		dashboardGPUs.Store(nil)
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
		snapshot = &gpustatus.Snapshot{At: at, NodeID: n.ID, Devices: make(map[string]gpustatus.Device), PrivatePools: make(map[uint]bool)}
		db := global.GVA_DB.WithContext(ctx)
		owners, holds, sharingErr := gpuSharingRows(db, n.ID, at)
		policy, policyErr := idlePolicy(db)
		pool := nodeResources{owners: owners, holds: holds}
		for _, row := range owners {
			if row.OwnerID != 0 {
				snapshot.PrivatePools[row.OwnerID] = true
			}
		}
		for _, c := range n.Cards {
			state := c.State
			if state == "external" && c.Probe == "checking" && c.container == "" && !c.Isolated {
				// The collector can see the verifier's own CUDA allocation.
				state = "checking"
			}
			requestable := sharingErr == nil && policyErr == nil && n.Reason == "" && pool.eligible(c.UUID, 0, false) &&
				!slices.Contains(policy.ExemptIDs, c.instanceID) && idlePublicCard(c)
			snapshot.Devices[c.UUID] = gpustatus.Device{State: state, InstanceID: c.instanceID, Requestable: requestable, NeedsVerification: c.Verification == "expired"}
		}
	}
	if snapshot != nil {
		err = snapshot.MeasureIdle(global.GVA_DB.WithContext(ctx))
	}
	dashboardGPUs.Store(snapshot)
	return err
}
