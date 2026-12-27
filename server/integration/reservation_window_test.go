package integration

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	svc "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

func TestMentorReservationWindow(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f) // One eligible GPU, one isolated.
	login := f.memberLogin(t)
	owner, _ := login(1)
	teacher, viewer := login(2)
	const path = "/instance/gpuUsage"
	query := fmt.Sprintf("%s?mentor=true&nodeId=%d", path, node)
	grant := map[string]any{"viewerId": teacher, "ownerId": owner, "grant": true}
	expectFileResponse(t, f.json("POST", path, f.admin, grant), 0, nil)
	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(time.Hour)
	end := start.Add(time.Hour)
	rows := []model.GPURequest{
		{NodeID: node, OwnerID: owner, OwnerSubject: "medai-pulse:user:1", WorkspaceID: "1", GPUs: 2, Status: "queued", StartsAt: &start, EndsAt: &end},
		{NodeID: node, OwnerID: 987654, InstanceID: 678912, GPUs: 1, Status: "booked", StartsAt: &start, EndsAt: &end, Reason: "private-project"},
	}
	if err := f.db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	read := func() svc.ReservationSlot {
		t.Helper()
		var r svc.GPUReport
		res := f.call("GET", query, viewer, "", nil, nil)
		expectFileResponse(t, res, 0, &r)
		if strings.Contains(res.Body.String(), "private-project") || strings.Contains(res.Body.String(), "\"ownerId\":987654") || strings.Contains(res.Body.String(), "\"instanceId\":678912") {
			t.Fatal("unscoped details")
		}
		w := r.Reservations
		if w == nil || w.To.Sub(w.From) != 168*time.Hour || len(w.Slots) != 3 || !w.Slots[1].From.Equal(start) || !w.Slots[1].To.Equal(end) {
			t.Fatalf("bad window %+v", w)
		}
		return w.Slots[1]
	}
	s := read()
	if s.Available == nil || *s.Available != 0 || s.Confirmed != 1 || s.Waiting != 2 || len(s.Members) != 1 || s.Members[0].OwnerID != owner {
		t.Fatal(s)
	}
	rows[0].WorkspaceID = "2"
	if err := f.db.Save(&rows[0]).Error; err != nil {
		t.Fatal(err)
	}
	if s = read(); len(s.Members) != 0 || s.Waiting != 2 {
		t.Fatal("old workspace must stay anonymous", s)
	}
	rows[1].Status = "cancelled"
	if err := f.db.Save(&rows[1]).Error; err != nil {
		t.Fatal(err)
	}
	if s = read(); s.Available == nil || *s.Available != 1 || s.Confirmed != 0 || s.Waiting != 2 {
		t.Fatal(s)
	}
	// The two-card waitlist moves to another day and gets confirmed.
	// A subsequent isolation leaves only one eligible device.
	start = start.AddDate(0, 0, 1)
	end = end.AddDate(0, 0, 1)
	rows[0].Status = "booked"
	if err := f.db.Save(&rows[0]).Error; err != nil {
		t.Fatal(err)
	}
	if s = read(); s.Available == nil || *s.Available != 0 || s.Confirmed != 2 || s.Waiting != 0 || s.Reason == "" {
		t.Fatal(s)
	}
	t.Setenv("MEDAI_ENGINE_SOCKET", filepath.Join(t.TempDir(), "offline.sock"))
	if s = read(); s.Available != nil || s.Reason == "" || s.Confirmed != 2 {
		t.Fatal(s)
	}
	grant["grant"] = false
	expectFileResponse(t, f.json("POST", path, f.admin, grant), 0, nil)
	expectFileResponse(t, f.call("GET", query, viewer, "", nil, nil), 7, nil)
}
