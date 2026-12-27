package integration

import (
	"fmt"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	svc "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

func TestMentorReservationWindowEarlyReturn(t *testing.T) {
	f := newContentionFixture(t, 3)
	owner, teacher, other := f.members[0], f.members[1], f.members[2]
	const path = "/instance/gpuUsage"
	grant := map[string]any{"viewerId": teacher.owner, "ownerId": owner.owner, "grant": true}
	expectFileResponse(t, f.json("POST", path, f.admin, grant), 0, nil)
	query := fmt.Sprintf("%s?mentor=true&nodeId=%d", path, f.node)

	now := time.Now().UTC().Truncate(time.Second)
	start, overlap, end := now.Add(-time.Hour), now.Add(time.Hour), now.Add(2*time.Hour)
	// Claiming finishes the queue request, but the allocation still owns card 2.
	rows := []model.GPURequest{
		{NodeID: f.node, OwnerID: owner.owner, InstanceID: owner.id, GPUs: 1, Status: "started", StartsAt: &start, EndsAt: &end, HeldAt: &start, FinishedAt: &start},
		{NodeID: f.node, OwnerID: other.owner, InstanceID: other.id, GPUs: 1, Status: "booked", StartsAt: &overlap, EndsAt: &end},
	}
	if err := f.db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	inst := model.Instance{UserId: ptr(int64(owner.owner)), NodeId: ptr(int64(f.node)), GPUDeviceIDs: []string{f.proof.Cards[2].UUID}}
	inst.ID = owner.id
	if err := svc.SyncGPUAllocation(f.db, inst, start, "running"); err != nil {
		t.Fatal(err)
	}
	f.free(t, 2)
	check := func(free int64) {
		t.Helper()
		var report svc.GPUReport
		expectFileResponse(t, f.call("GET", query, teacher.token, "", nil, nil), 0, &report)
		w := report.Reservations
		if w == nil || !w.From.Before(overlap) || len(w.Slots) != 3 {
			t.Fatalf("expected refresh before the overlapping booking: %+v", w)
		}
		bounds := []time.Time{w.From, overlap, end, w.To}
		for i, s := range w.Slots {
			confirmed := []int64{0, 1, 0}[i]
			if s.NodeID != f.node || !s.From.Equal(bounds[i]) || !s.To.Equal(bounds[i+1]) ||
				s.Confirmed != confirmed || s.Available == nil || *s.Available != free-confirmed {
				t.Fatalf("slot %d: want %d available, %d confirmed, got %+v", i, free-confirmed, confirmed, s)
			}
		}
	}
	check(2)
	if err := svc.SyncGPUAllocation(f.db, inst, now, "released"); err != nil {
		t.Fatal(err)
	}
	f.free(t, 3)
	check(3)
	check(3) // Refreshing again must neither credit the return twice nor reapply the claim.
	if got := svc.RecentCardHours(f.db, owner.owner, start); got != 1 {
		t.Fatalf("expected one card-hour through early return, got %v", got)
	}
}
