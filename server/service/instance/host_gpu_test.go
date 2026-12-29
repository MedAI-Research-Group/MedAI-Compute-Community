package instance

import (
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"testing"
	"time"
)

func TestHostHoldWindows(t *testing.T) {
	start := time.Now().UTC()
	h := model.HostGPUHold{Phase: "pending"}
	if observeHostHold(&h, start, "free") || h.Phase != "pending" {
		t.Fatal("unverified return")
	}
	activateHostHold(&h, start)
	if observeHostHold(&h, start.Add(119*time.Minute), "free") || !observeHostHold(&h, start.Add(120*time.Minute), "free") {
		t.Fatal("expected exactly 120 minutes")
	}
	if observeHostHold(&h, start.Add(120*time.Minute), "active") || h.Phase != "running" || !h.Until.IsZero() {
		t.Fatal("activity at deadline")
	}
	finish := start.Add(24 * time.Hour)
	if observeHostHold(&h, finish, "active") || observeHostHold(&h, finish.Add(time.Second), "free") {
		t.Fatal("expired during training")
	}
	if h.Phase != "idle" || !h.Until.Equal(finish.Add(time.Hour+time.Second)) {
		t.Fatal("missing cooldown")
	}
	if observeHostHold(&h, finish.Add(61*time.Minute), "free") {
		t.Fatal("sample gap counted as idle")
	}
	if observeHostHold(&h, finish.Add(61*time.Minute+time.Second), "active") || h.Phase != "running" {
		t.Fatal("restarted training")
	}
	end := finish.Add(62 * time.Minute)
	for i := 0; i <= 120; i++ {
		if observeHostHold(&h, end.Add(time.Duration(i)*30*time.Second), "free") != (i == 120) {
			t.Fatal("wrong idle deadline", i)
		}
	}
}
