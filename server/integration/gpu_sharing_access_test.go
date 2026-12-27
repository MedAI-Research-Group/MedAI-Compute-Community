package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

func TestGPUSharingLastPublicCard(t *testing.T) {
	f := contributorFixture(t, 2)
	var sample strings.Builder
	for i, c := range f.proof.Cards {
		used := 4096
		if i == 3 {
			used = 0
		}
		fmt.Fprintf(&sample, "%d, %s, NVIDIA L20, %d, 46068, 0, 30, 0\n", i, c.UUID, used)
	}
	if err := os.WriteFile(os.Getenv("MEDAI_GPU_INVENTORY_FILE"), []byte(sample.String()), 0600); err != nil {
		t.Fatal(err)
	}
	owner, peer := f.members[0], f.members[1]
	const path = "/instance/switchSpec"
	req := map[string]any{"action": "preview", "gpus": 1, "instanceId": owner.id, "allowBorrow": true, "devices": []string{f.proof.Cards[3].UUID}}
	expectFileResponse(t, f.json("POST", path, owner.token, req), 7, nil)
	expectFileResponse(t, f.json("POST", path, f.admin, req), 7, nil)
	req["instanceId"], req["allowBorrow"] = peer.id, false
	var preview struct {
		Token                    string
		PublicGPUs, BorrowedGPUs int
	}
	expectFileResponse(t, f.json("POST", path, peer.token, req), 0, &preview)
	if preview.PublicGPUs != 1 || preview.BorrowedGPUs != 0 {
		t.Fatal(preview)
	}
	req["action"], req["token"] = "cancel", preview.Token
	expectFileResponse(t, f.json("POST", path, peer.token, req), 0, nil)
}

func TestGPUSharingBorrowerCannotManageContributor(t *testing.T) {
	f := newRecallFixture(t)
	owner, peer := f.members[0], f.members[1]
	for _, tc := range []struct{ method, action string }{
		{"POST", "stopInstance"}, {"POST", "startInstance"}, {"POST", "restartInstance"}, {"DELETE", "deleteInstance"},
	} {
		url := fmt.Sprintf("/instance/%s?ID=%d", tc.action, owner.id)
		expectFileResponse(t, f.call(tc.method, url, peer.token, "", nil, nil), 7, nil)
	}
	expectFileResponse(t, f.json("POST", "/instance/switchSpec", peer.token, map[string]any{"action": "preview", "gpus": 0, "instanceId": owner.id}), 7, nil)
	f.recall(t, 1, 7, "preview", "", 4)
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/findInstance?ID=%d", owner.id), owner.token, "", nil, nil), 0, nil)
}

func TestGPUSharingCheckpointRetention(t *testing.T) {
	f := newRecallFixture(t)
	var dir model.WorkDirectory
	if err := f.db.Where("owner_id = ?", f.members[1].owner).First(&dir).Error; err != nil {
		t.Fatal(err)
	}
	checkpoint := filepath.Join(dir.Path, "checkpoint.bin")
	const saved = "saved training state"
	if err := os.WriteFile(checkpoint, []byte(saved), 0600); err != nil {
		t.Fatal(err)
	}
	p := f.recall(t, 0, 0, "preview", "", 4)
	f.recall(t, 0, 0, "confirm", p.Token, 4)
	f.checkStopped(t)
	if b, err := os.ReadFile(checkpoint); err != nil || string(b) != saved {
		t.Fatalf("saved checkpoint unavailable after recall: %v", err)
	}
}
