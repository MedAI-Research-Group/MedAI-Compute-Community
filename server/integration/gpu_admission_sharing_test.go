package integration

import (
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"testing"
	"time"
)

func contributorFixture(t *testing.T, count int) contentionFixture {
	t.Helper()
	f := newContentionFixture(t, count)

	for i, c := range f.proof.Cards {
		row := model.GPUOwnership{NodeID: f.node, UUID: c.UUID, Version: 1}
		if i >= 4 {
			row.OwnerID = f.members[0].owner
		}
		if err := f.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func TestGPUContributor(t *testing.T) {
	f := contributorFixture(t, 2)
	f.free(t, 4)
	a, b := f.members[0], f.members[1]
	for _, tc := range []struct {
		m    contender
		code int
	}{{a, 7}, {b, 0}} {
		body := map[string]any{"action": "preview", "instanceId": tc.m.id, "gpus": 1, "allowBorrow": true}
		var p struct{ Token string }
		expectFileResponse(t, f.json("POST", "/instance/switchSpec", tc.m.token, body), tc.code, &p)
		if tc.code == 0 {
			body["action"], body["token"] = "cancel", p.Token
			expectFileResponse(t, f.json("POST", "/instance/switchSpec", tc.m.token, body), 0, nil)
		}
	}
}

func TestGPUBorrowPreview(t *testing.T) {
	f := contributorFixture(t, 2)
	f.free(t, 2)
	a, b := f.members[0], f.members[1]
	contribute := func(i int) {
		if err := f.db.Model(&model.GPUOwnership{}).Where("node_id=? AND uuid=?", f.node, f.proof.Cards[i].UUID).Update("owner_id", a.owner).Error; err != nil {
			t.Fatal(err)
		}
	}
	contribute(0)
	var out struct {
		Token                    string
		PublicGPUs, BorrowedGPUs int
	}
	body := map[string]any{"action": "preview", "instanceId": b.id, "gpus": 1, "allowBorrow": true}
	call := func(code int) {
		t.Helper()
		expectFileResponse(t, f.json("POST", "/instance/switchSpec", b.token, body), code, &out)
	}
	call(0)
	if out.PublicGPUs != 1 || out.BorrowedGPUs != 0 {
		t.Fatalf("public card should win: %+v", out)
	}
	contribute(1)
	body["action"], body["token"] = "confirm", out.Token
	call(7)
	body["action"] = "preview"
	delete(body, "allowBorrow")
	call(7)
	body["allowBorrow"] = true
	call(0)
	if out.BorrowedGPUs != 1 || out.PublicGPUs != 0 {
		t.Fatalf("expected one borrowed card: %+v", out)
	}
	body["action"], body["token"] = "cancel", out.Token
	call(0)
}

func TestGPUHoldCapacity(t *testing.T) {
	f := contributorFixture(t, 2)
	f.free(t, 8)
	a, b := f.members[0], f.members[1]
	for i, state := range map[int]string{4: "held", 5: "pending"} {
		h := model.GPURecall{NodeID: f.node, UUID: f.proof.Cards[i].UUID, OwnerID: a.owner, Status: state, ExpiresAt: ptr(time.Now().Add(time.Hour))}
		if err := f.db.Create(&h).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.Where("node_id=? AND uuid=?", f.node, f.proof.Cards[7].UUID).Delete(&model.GPUOwnership{}).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		m    contender
		want int
	}{{a, 2}, {b, 4}} {
		var report struct{ Capacity struct{ Available int } }
		expectFileResponse(t, f.call("GET", contentionPath, tc.m.token, "", nil, nil), 0, &report)
		if report.Capacity.Available != tc.want {
			t.Fatalf("member %d got %d available, want %d", tc.m.owner, report.Capacity.Available, tc.want)
		}
	}
	f.free(t, 5)
	for _, tc := range []struct {
		m    contender
		code int
	}{{a, 0}, {b, 0}} {
		body := map[string]any{"action": "preview", "instanceId": tc.m.id, "gpus": 1}
		var p struct{ Token string }
		expectFileResponse(t, f.json("POST", "/instance/switchSpec", tc.m.token, body), tc.code, &p)
		if tc.code == 0 {
			body["action"], body["token"] = "cancel", p.Token
			expectFileResponse(t, f.json("POST", "/instance/switchSpec", tc.m.token, body), 0, nil)
		}
	}
}

func TestGPUQueueSharing(t *testing.T) {
	f := contributorFixture(t, 3)
	a, b, c := f.members[0], f.members[1], f.members[2]
	if err := f.db.Model(&model.GPUOwnership{}).Where("node_id=? AND uuid=?", f.node, f.proof.Cards[0].UUID).Update("owner_id", a.owner).Error; err != nil {
		t.Fatal(err)
	}
	for _, m := range []contender{b, c} {
		expectFileResponse(t, f.json("POST", contentionPath, m.token, map[string]any{"action": "join", "requestId": "join", "instanceId": m.id, "gpus": 1, "allowBorrow": m == c}), 0, nil)
	}
	f.free(t, 1)
	f.at(t, time.Now().Add(2*time.Hour))
	f.request(t, b, "queued")
	f.request(t, c, "held")
}
