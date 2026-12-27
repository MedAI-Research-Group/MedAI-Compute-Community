package integration

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

const sharingPath = "/instance/gpuSharing"

func TestGPUSharingBorrowerVisibility(t *testing.T) {
	f := newRecallFixture(t)
	preview := f.recall(t, 0, 0, "preview", "", 4)
	if len(preview.Instances) != 1 || preview.Instances[0].BorrowerName == "" {
		t.Fatal("same group should see borrower", preview)
	}
	// A member's current group cannot grant access to another group's allocation.
	if err := f.db.Model(&model.GPUAllocation{}).Where("instance_id = ?", f.members[1].id).Update("workspace_id", "2").Error; err != nil {
		t.Fatal(err)
	}
	other := f.recall(t, 0, 0, "preview", "", 4)
	if len(other.Instances) != 1 || other.Instances[0].BorrowerName != "" || other.Instances[0].InstanceID != f.members[1].id {
		t.Fatal("expected only affected instance details across groups", other)
	}
	var view struct {
		Cards []struct{ BorrowerName string }
	}
	expectFileResponse(t, f.call("GET", sharingPath, f.members[0].token, "", nil, nil), 0, &view)
	for _, c := range view.Cards {
		if c.BorrowerName != "" {
			t.Fatal("borrower disclosed across groups")
		}
	}
	result := f.recall(t, 0, 0, "confirm", other.Token, 4)
	if len(result.Instances) != 1 || result.Instances[0].BorrowerName != "" || !f.machine.stopped {
		t.Fatal("recall must work without disclosing the borrower", result)
	}
}

func sharingFixtureCards(f contentionFixture) []map[string]any {
	var cards []map[string]any
	for i, c := range f.proof.Cards {
		var owner uint
		if i >= 4 {
			owner = f.members[0].owner
		}
		cards = append(cards, map[string]any{"uuid": c.UUID, "ownerId": owner})
	}
	return cards
}

func TestGPUSharingDashboardUpdate(t *testing.T) {
	f := newContentionFixture(t, 1)
	f.free(t, 8)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); service.RunDashboardUpdates(ctx) }()
	defer func() { cancel(); <-done }()
	if err := service.RefreshDashboardGPUs(ctx); err != nil {
		t.Fatal(err)
	}
	before := service.DashboardGPUs()
	if before == nil || len(before.Devices) != 8 {
		t.Fatal("missing initial eight-card snapshot")
	}
	req := map[string]any{"action": "preview", "nodeId": f.node, "cards": sharingFixtureCards(f)}
	var preview struct{ Token string }
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, req), 0, &preview)
	req["action"], req["token"] = "confirm", preview.Token
	at := time.Now()
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, req), 0, nil)
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if got := service.DashboardGPUs(); got != nil && got.At.After(at) && len(got.Devices) == 8 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("dashboard still has the snapshot from before confirmation")
}

func TestGPUSharingHoldUsage(t *testing.T) {
	f := newContentionFixture(t, 2)
	a, b := f.members[0], f.members[1]
	start := time.Date(2026, 2, 1, 1, 0, 0, 0, time.UTC)
	device := f.proof.Cards[5].UUID
	held := model.GPURecall{OwnerID: a.owner, NodeID: f.node, UUID: device, InstanceID: b.id, BorrowerID: b.owner, Status: "held", CreatedAt: start.Add(-time.Minute), ExpiresAt: ptr(start.Add(15 * time.Minute))}
	if err := f.db.Create(&model.GPUOwnership{NodeID: f.node, UUID: device, OwnerID: a.owner, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Create(&held).Error; err != nil {
		t.Fatal(err)
	}
	claimed := model.Instance{NodeId: ptr(int64(f.node)), UserId: ptr(int64(a.owner)), GPUDeviceIDs: []string{device}}
	claimed.ID = a.id
	if err := service.SyncGPUAllocation(f.db, claimed, start.Add(5*time.Minute), "running"); err != nil {
		t.Fatal(err)
	}
	if err := service.SyncGPUAllocation(f.db, claimed, start.Add(65*time.Minute), "released"); err != nil {
		t.Fatal(err)
	}
	path := "/instance/gpuUsage?period=custom&from=2026-02-01&to=2026-02-01&device=" + device
	var report service.GPUReport
	expectFileResponse(t, f.call("GET", path, a.token, "", nil, nil), 0, &report)
	if report.HoldMinutes != 5 || report.CardHours != 1 {
		t.Fatalf("hold minutes %v, running hours %v", report.HoldMinutes, report.CardHours)
	}
	var other service.GPUReport
	expectFileResponse(t, f.call("GET", path, b.token, "", nil, nil), 0, &other)
	if other.HoldMinutes != 0 || other.CardHours != 0 {
		t.Fatal("private hold attributed to borrower")
	}
}

func TestGPUSharingOwnership(t *testing.T) {
	f := newContentionFixture(t, 2)
	f.free(t, 8)
	var admin struct {
		Admin, Managed bool
		Cards          []struct {
			UUID    string
			OwnerID uint
		}
	}
	expectFileResponse(t, f.call("GET", sharingPath, f.admin, "", nil, nil), 0, &admin)
	if !admin.Admin || admin.Managed || len(admin.Cards) != 8 {
		t.Fatal(admin)
	}
	a, b := f.members[0], f.members[1]
	input := map[string]any{"action": "preview", "nodeId": f.node, "cards": sharingFixtureCards(f)}
	var preview struct {
		Token     string
		Conflicts []string
	}
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, input), 0, &preview)
	if preview.Token == "" || len(preview.Conflicts) > 0 {
		t.Fatal(preview)
	}
	input["action"], input["token"] = "confirm", preview.Token
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, input), 0, nil)
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, input), 7, nil)
	var mine struct {
		Contributor, Managed bool
		Cards                []struct {
			Index   int
			OwnerID uint
			State   string
		}
		Accounts, Events []any
	}
	expectFileResponse(t, f.call("GET", sharingPath, a.token, "", nil, nil), 0, &mine)
	if !mine.Contributor || !mine.Managed || len(mine.Cards) != 4 || len(mine.Accounts)+len(mine.Events) != 0 {
		t.Fatal(mine)
	}
	for _, card := range mine.Cards {
		if card.Index < 4 || card.OwnerID != a.owner || card.State != "free" {
			t.Fatal(card)
		}
	}
	var other struct {
		Contributor, Managed    bool
		Cards, Accounts, Events []any
	}
	expectFileResponse(t, f.call("GET", sharingPath, b.token, "", nil, nil), 0, &other)
	if other.Contributor || !other.Managed || len(other.Cards)+len(other.Accounts)+len(other.Events) != 0 {
		t.Fatal(other)
	}
	expectFileResponse(t, f.call("GET", sharingPath, f.admin, "", nil, nil), 0, &admin)
	if !admin.Managed || len(admin.Cards) != 8 || admin.Cards[3].OwnerID != 0 || admin.Cards[4].OwnerID != a.owner {
		t.Fatal(admin)
	}
	// Replay two observations of the same borrowing interval. Only one event
	// should appear through the administrator's history.
	now := time.Now().UTC()
	borrowed := model.Instance{NodeId: ptr(int64(f.node)), UserId: ptr(int64(b.owner)), GPUDeviceIDs: []string{f.proof.Cards[4].UUID}}
	borrowed.ID = b.id
	for i := range 2 {
		if err := service.SyncGPUAllocation(f.db, borrowed, now.Add(time.Duration(i)*time.Second), "running"); err != nil {
			t.Fatal(err)
		}
	}
	var history struct {
		Events []struct {
			Action, UUID      string
			Actor, InstanceID uint
		}
	}
	expectFileResponse(t, f.call("GET", sharingPath, f.admin, "", nil, nil), 0, &history)
	var logged int
	for _, e := range history.Events {
		if e.Action == "borrow" && e.Actor == b.owner && e.InstanceID == b.id && e.UUID == borrowed.GPUDeviceIDs[0] {
			logged++
		}
	}
	if logged != 1 {
		t.Fatalf("borrow events = %d, want 1", logged)
	}
}

func TestGPUSharingConflictAndAuthorization(t *testing.T) {
	f := newContentionFixture(t, 2)
	f.free(t, 8)
	cards := sharingFixtureCards(f)
	input := map[string]any{"action": "preview", "nodeId": f.node, "cards": cards}
	denied := f.json("POST", sharingPath, f.members[0].token, input)
	if denied.Code != 403 {
		expectFileResponse(t, denied, 7, nil)
	}
	var p struct {
		Token     string
		Conflicts []string
	}
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, input), 0, &p)
	if p.Token == "" {
		t.Fatal(p)
	}
	input["action"], input["token"] = "confirm", p.Token
	cards[7]["ownerId"] = f.members[1].owner
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, input), 7, nil)
	cards[7]["ownerId"] = f.members[0].owner
	input["action"] = "preview"
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, input), 0, &p)
	f.free(t, 4)
	input["action"], input["token"] = "confirm", p.Token
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, input), 7, nil)
	input["action"] = "preview"
	p.Token = ""
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, input), 0, &p)
	if p.Token != "" || len(p.Conflicts) == 0 {
		t.Fatal(p)
	}
	var view struct{ Managed bool }
	expectFileResponse(t, f.call("GET", sharingPath, f.admin, "", nil, nil), 0, &view)
	if view.Managed {
		t.Fatal("conflicting change modified ownership")
	}
}

func TestGPUSharingBookingCapacity(t *testing.T) {
	f := contributorFixture(t, 3)
	f.free(t, 8)
	b := f.members[1]
	start := time.Now().UTC().Add(time.Hour)
	expectFileResponse(t, f.json("POST", contentionPath, b.token, map[string]any{"action": "book", "requestId": "book", "instanceId": b.id, "gpus": 1, "startsAt": start, "endsAt": start.Add(time.Hour)}), 0, nil)
	cards := sharingFixtureCards(f)
	cards[7]["ownerId"] = f.members[2].owner
	input := map[string]any{"action": "preview", "nodeId": f.node, "cards": cards}
	var plan struct {
		Token     string
		Conflicts []string
	}
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, input), 0, &plan)
	if plan.Token == "" || len(plan.Conflicts) != 0 {
		t.Fatal(plan)
	}
	input["action"], input["token"] = "confirm", plan.Token
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, input), 0, nil)
	for j := range 4 {
		cards[j]["ownerId"] = f.members[0].owner
	}
	input["action"] = "preview"
	plan.Token = ""
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, input), 0, &plan)
	if len(plan.Conflicts) == 0 || plan.Token != "" {
		t.Fatal(plan)
	}
}

func TestGPUSharingReindex(t *testing.T) {
	f := newContentionFixture(t, 1)
	f.free(t, 8)
	in := map[string]any{"action": "preview", "nodeId": f.node, "cards": sharingFixtureCards(f)}
	var preview struct{ Token string }
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, in), 0, &preview)
	in["action"], in["token"] = "confirm", preview.Token
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, in), 0, nil)
	var sample strings.Builder
	for i, c := range f.proof.Cards {
		fmt.Fprintf(&sample, "%d, %s, NVIDIA L20, 0, 46068, 0, 30, 0\n", 7-i, c.UUID)
	}
	if err := os.WriteFile(os.Getenv("MEDAI_GPU_INVENTORY_FILE"), []byte(sample.String()), 0600); err != nil {
		t.Fatal(err)
	}
	var view struct {
		Cards []struct {
			Index int
			UUID  string
		}
	}
	expectFileResponse(t, f.call("GET", sharingPath, f.members[0].token, "", nil, nil), 0, &view)
	if len(view.Cards) != 4 {
		t.Fatal(view)
	}
	for _, c := range view.Cards {
		if c.Index >= 4 || c.UUID != f.proof.Cards[7-c.Index].UUID {
			t.Fatal(c)
		}
	}
}

func TestGPUSharingPendingHandoff(t *testing.T) {
	f := newContentionFixture(t, 1)
	f.free(t, 8)
	// A candidate container may already have started even if no allocation
	// was published yet. The administrator must see that uncertainty.
	m := f.members[0]
	handoff := model.SwitchHandoff{InstanceID: m.id, NodeID: int64(f.node), UserID: int64(m.owner), CandidateName: "test-candidate", StartRequested: true}
	if err := f.db.Create(&handoff).Error; err != nil {
		t.Fatal(err)
	}
	in := map[string]any{"action": "preview", "nodeId": f.node, "cards": sharingFixtureCards(f)}
	var preview struct {
		Token     string
		Conflicts []string
	}
	expectFileResponse(t, f.json("POST", sharingPath, f.admin, in), 0, &preview)
	if preview.Token != "" || len(preview.Conflicts) == 0 {
		t.Fatal("pending container handoff did not block reassignment")
	}
}
