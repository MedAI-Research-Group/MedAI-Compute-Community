package instance

import (
	"slices"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/service/gpustatus"
)

func TestDashboardRefreshDuringSwitch(t *testing.T) {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	initial := &gpustatus.Snapshot{At: time.Now(), NodeID: 1, Devices: map[string]gpustatus.Device{"A": {State: "available"}}}
	original := dashboardGPUs.Swap(initial)
	defer dashboardGPUs.Store(original)
	events := dashboardChanges
	dashboardChanges = make(chan struct{}, 1)
	defer func() { dashboardChanges = events }()

	checkBusy := func() {
		t.Helper()
		done := make(chan bool, 1)
		go func() {
			ok, err := tryDashboardRefresh(t.Context())
			done <- !ok && err == nil
		}()
		select {
		case skipped := <-done:
			if !skipped {
				t.Fatal("refresh should defer")
			}
		case <-time.After(time.Second):
			t.Fatal("dashboard blocked behind admission")
		}
	}
	checkBusy()
	if got := DashboardGPUs(); !got.Updating || got.At != initial.At || initial.Updating {
		t.Fatal("busy probe lost or changed previous snapshot")
	}
	finish := dashboardSwitch(1, []string{"B"}, []string{"A"})
	checkBusy()
	markDashboardUpdating(initial)
	active := DashboardGPUs()
	if !slices.Equal(active.Switching, []string{"B", "A"}) || active.Devices["A"].State != "available" {
		t.Fatal("lost handoff or last observation")
	}
	finish()
	if got := DashboardGPUs(); !got.Updating || len(got.Switching) != 0 || len(active.Switching) != 2 {
		t.Fatal("handoff completion should await a fresh probe without mutating readers")
	}
	select {
	case <-dashboardChanges:
	default:
		t.Fatal("missing immediate refresh")
	}
}
