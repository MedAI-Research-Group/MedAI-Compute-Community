package integration

import "testing"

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
}
