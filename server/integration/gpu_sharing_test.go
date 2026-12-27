package integration

import (
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"testing"
	"time"
)

const sharingPath = "/instance/gpuSharing"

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
	var cards []map[string]any
	for i, c := range f.proof.Cards {
		var owner uint
		if i >= 4 {
			owner = a.owner
		}
		cards = append(cards, map[string]any{"uuid": c.UUID, "ownerId": owner})
	}
	input := map[string]any{"action": "preview", "nodeId": f.node, "cards": cards}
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
	var cards []map[string]any
	for i, c := range f.proof.Cards {
		var owner uint
		if i >= 4 {
			owner = f.members[0].owner
		}
		cards = append(cards, map[string]any{"uuid": c.UUID, "ownerId": owner})
	}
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
