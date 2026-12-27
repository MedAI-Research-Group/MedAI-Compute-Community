package instance

import (
	"context"
	"os"
	"sync/atomic"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpustatus"
)

var dashboardGPUs atomic.Pointer[gpustatus.Snapshot]

func DashboardGPUs() *gpustatus.Snapshot { return dashboardGPUs.Load() }

// Probe once on the health-check schedule, never on the HTTP request path.
// A failed or ambiguous probe must not advertise capacity.
func RefreshDashboardGPUs(ctx context.Context) error {
	if os.Getenv("MEDAI_GPU_INVENTORY_FILE") == "" {
		dashboardGPUs.Store(nil)
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	at := time.Now().UTC()
	nodes, err := GPUInventory(ctx)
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
		snapshot = &gpustatus.Snapshot{At: at, NodeID: n.ID, Devices: make(map[string]gpustatus.Device)}
		for _, c := range n.Cards {
			snapshot.Devices[c.UUID] = gpustatus.Device{State: c.State, InstanceID: c.instanceID}
		}
	}
	if snapshot != nil {
		err = snapshot.MeasureIdle(global.GVA_DB.WithContext(ctx))
	}
	dashboardGPUs.Store(snapshot)
	return err
}
