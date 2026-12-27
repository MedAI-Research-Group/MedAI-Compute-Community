package integration

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

func TestGPUInterruptedVerificationRecovery(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	// Simulate a restored DB with a manager that died after reserving the card.
	interrupted := model.GPUControl{NodeID: node, UUID: strings.ToLower(verifyUUID),
		Probe: "checking", Attempt: "11111111-1111-4111-8111-111111111111",
		StartedAt: time.Now().UTC().Add(-5 * time.Minute), Isolated: true, Reason: "repair"}
	if err := f.db.Create(&interrupted).Error; err != nil {
		t.Fatal(err)
	}
	check := func(probe string) {
		t.Helper()
		nodes, err := service.GPUInventory(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range nodes {
			if n.ID != node {
				continue
			}
			c := n.Cards[0]
			if n.Available != 0 || c.Probe != probe || !c.Isolated || c.CanRelease ||
				(probe == "failed" && (c.ProbeFailure == "" || c.ConsecutiveFailures != 1)) {
				t.Fatal(c)
			}
			return
		}
		t.Fatal("missing GPU node")
	}
	file := os.Getenv("MEDAI_GPU_INVENTORY_FILE")
	idle, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	busy := strings.Replace(string(idle), "L20, 0,", "L20, 512,", 1)
	if err := os.WriteFile(file, []byte(busy), 0600); err != nil {
		t.Fatal(err)
	}
	check("checking")
	if err := os.WriteFile(file, idle, 0600); err != nil {
		t.Fatal(err)
	}
	check("failed")
	check("failed")
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, service.GPUOperation{
		NodeID: node, UUID: verifyUUID, Action: "release", Reason: "stale", Confirm: true,
	}), 7, nil)
}

func TestGPURebuiltEngineCannotReuseMatchingFiles(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	path := os.Getenv("MEDAI_GPU_PROOF_FILE")
	data, err := os.ReadFile(path)
	var p service.GPUProof
	if err != nil || json.Unmarshal(data, &p) != nil {
		t.Fatal(err)
	}
	p.Policy = "single-v2"
	p.Generation = "old-boot:42:123"
	for i := range p.Cards {
		p.Cards[i].GPUEnvironment = p.GPUEnvironment
	}
	writeGPUFixture(t, "", p)
	writeGPUFixture(t, ".environment", p.GPUEnvironment)
	nodes, err := service.GPUInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if n.ID == node && n.Available == 0 && n.Reason != "" {
			return
		}
	}
	t.Fatal(nodes)
}

func TestGPUReplayedSuccessCannotReplaceLatestVerification(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	latest := model.GPUControl{NodeID: node, UUID: strings.ToLower(verifyUUID),
		Attempt: "22222222-2222-4222-8222-222222222222", VerifiedAttempt: "22222222-2222-4222-8222-222222222222"}
	if err := f.db.Create(&latest).Error; err != nil {
		t.Fatal(err)
	}
	nodes, err := service.GPUInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if n.ID == node && n.Available == 0 && n.Cards[0].State == "failed" && n.Cards[1].State == "expired" {
			return
		}
	}
	t.Fatal(nodes)
}
