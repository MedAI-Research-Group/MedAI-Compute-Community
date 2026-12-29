package integration

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

const gpuAdminPath = "/instance/gpuInventory"
const verifyUUID = "GPU-12345678-aaaa-aaaa-aaaa-123456789abc"

// The real collector publishes independently of the verifier. EOF means the
// manager has read the success reply and recorded its wall-clock timestamp.
func replyGPUProbePassed(t *testing.T, conn net.Conn) {
	t.Helper()
	if _, err := conn.Write([]byte("passed\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Read(make([]byte, 1)); err != io.EOF {
		t.Fatal("expected manager to close verifier connection", err)
	}
}

func refreshGPUProbeSample(t *testing.T, conn net.Conn) {
	t.Helper()
	replyGPUProbePassed(t, conn)
	now := time.Now()
	if err := os.Chtimes(os.Getenv("MEDAI_GPU_INVENTORY_FILE"), now, now); err != nil {
		t.Fatal(err)
	}
}

func TestGPUProbeWaitsForPostProbeSample(t *testing.T) {
	for _, tc := range []struct {
		name, during, after string
		wantFailure         bool
	}{
		{"probe released", "512", "0", false},
		{"new allocation", "0", "512", true},
		{"collector stalled", "0", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFileFixture(t)
			node := mockGPUNode(t, f)
			path := filepath.Join(t.TempDir(), "probe.sock")
			l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			t.Setenv("MEDAI_GPU_VERIFIER_SOCKET", path)
			inventory := os.Getenv("MEDAI_GPU_INVENTORY_FILE")
			idle, err := os.ReadFile(inventory)
			if err != nil {
				t.Fatal(err)
			}
			sample := func(used string) {
				t.Helper()
				data := strings.Replace(string(idle), "L20, 0,", "L20, "+used+",", 1)
				if err := os.WriteFile(inventory+".next", []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
				// Kernel write timestamps can be rounded down to the last clock tick.
				now := time.Now()
				if err := os.Chtimes(inventory+".next", now, now); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(inventory+".next", inventory); err != nil {
					t.Fatal(err)
				}
			}
			op := service.GPUOperation{NodeID: node, UUID: verifyUUID, Action: "verify", Reason: "sampling"}
			done := make(chan error, 1)
			go func() { done <- service.ReverifyGPU(t.Context(), 1, op) }()
			l.SetDeadline(time.Now().Add(5 * time.Second))
			conn, err := l.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			conn.Write([]byte("ready\n"))
			var req service.GPUProbeRequest
			if err := json.NewDecoder(conn).Decode(&req); err != nil {
				t.Fatal(err)
			}
			sample(tc.during)
			raw, err := os.ReadFile(os.Getenv("MEDAI_GPU_PROOF_FILE"))
			var proof service.GPUProof
			if err != nil || json.Unmarshal(raw, &proof) != nil {
				t.Fatal("invalid proof fixture", err)
			}
			c := &proof.Cards[0]
			c.Attempt, c.PassedAt = req.Attempt, time.Now().UTC()
			c.ExpiresAt = c.PassedAt.Add(24 * time.Hour)
			writeGPUFixture(t, "", proof)
			replyGPUProbePassed(t, conn)
			// Other admissions can still read inventory. This card must stay held.
			if card := inventoryCards(t, node)[0]; card.Probe != "checking" || card.State == "available" {
				t.Fatal("released before a post-probe sample", card)
			}
			if tc.after != "" {
				sample(tc.after)
			}
			if err := <-done; (err != nil) != tc.wantFailure {
				t.Fatal("wrong verification outcome", err)
			}
			card := inventoryCards(t, node)[0]
			if tc.wantFailure {
				if card.Probe != "failed" || card.ConsecutiveFailures != 1 || card.State == "available" {
					t.Fatal(card)
				}
				if tc.after == "" && !strings.Contains(card.ProbeFailure, "未收到新的 GPU 采样") ||
					tc.after != "" && card.State != "external" {
					t.Fatal(card)
				}
			} else if card.Probe != "" || card.State != "available" || card.ConsecutiveFailures != 0 {
				t.Fatal(card)
			}
		})
	}
}

func TestGPURequestPause(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	_, member := f.memberLogin(t)(1)
	req := service.GPUOperation{NodeID: node, ControlKey: strings.Repeat("0", 64), Action: "pause", Reason: "test"}
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, req), 7, nil)
	req.ControlKey = fmt.Sprintf("%x", sha256.Sum256([]byte(verifyUUID)))
	expectFileResponse(t, f.json("POST", gpuAdminPath, member, req), 7, nil)
	check := func(paused bool, available int64, state string) {
		t.Helper()
		var nodes []service.GPUNode
		expectFileResponse(t, f.call("GET", gpuAdminPath, f.admin, "", nil, nil), 0, &nodes)
		for _, n := range nodes {
			if n.ID != node || n.Available != available {
				continue
			}
			for _, c := range n.Cards {
				if c.UUID == verifyUUID && c.RequestsPaused == paused && c.State == state && !c.Isolated && c.Verification == "passed" {
					return
				}
			}
		}
		t.Fatal(nodes)
	}
	check(false, 1, "available")
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, req), 0, nil)
	check(true, 0, "paused")
	req.Action = "resume"
	expectFileResponse(t, f.json("POST", gpuAdminPath, member, req), 7, nil)
	check(true, 0, "paused")
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, req), 0, nil)
	check(false, 1, "available")
}

func TestDashboardGPUVerification(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	_, member := f.memberLogin(t)(1)
	path := filepath.Join(t.TempDir(), "probe.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	t.Setenv("MEDAI_GPU_VERIFIER_SOCKET", path)
	raw, err := os.ReadFile(os.Getenv("MEDAI_GPU_PROOF_FILE"))
	var proof service.GPUProof
	if err != nil || json.Unmarshal(raw, &proof) != nil {
		t.Fatal("invalid proof fixture", err)
	}
	card := proof.Cards[0]
	proof.Cards = proof.Cards[1:]
	writeGPUFixture(t, "", proof)
	op := service.GPUOperation{NodeID: node, ControlKey: fmt.Sprintf("%x", sha256.Sum256([]byte(card.UUID))), Action: "pause", Reason: "dashboard"}
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, op), 0, nil)
	op.Action = "verify"
	expectFileResponse(t, f.json("POST", gpuAdminPath, member, op), 7, nil)
	op.UUID = card.UUID
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, op), 7, nil)
	op.UUID = ""
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- f.json("POST", gpuAdminPath, f.admin, op) }()
	l.SetDeadline(time.Now().Add(5 * time.Second))
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(8 * time.Second))
	conn.Write([]byte("ready\n"))
	var req service.GPUProbeRequest
	if err := json.NewDecoder(conn).Decode(&req); err != nil || req.UUID != card.UUID || req.Attempt == "" {
		t.Fatal(req, err)
	}
	card.Attempt, card.PassedAt = req.Attempt, time.Now().UTC()
	card.ExpiresAt = card.PassedAt.Add(24 * time.Hour)
	proof.Cards = append(proof.Cards, card)
	writeGPUFixture(t, "", proof)
	refreshGPUProbeSample(t, conn)
	expectFileResponse(t, <-done, 0, nil)
	if got := inventoryCards(t, node)[0]; got.State != "paused" || !got.RequestsPaused || got.Verification != "passed" {
		t.Fatal(got)
	}
	// A repeated click on an older snapshot cannot start another probe.
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, op), 7, nil)
}

func TestGPUAdministrativeHold(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	_, member := f.memberLogin(t)(1)
	req := service.GPUOperation{NodeID: node, UUID: verifyUUID, Action: "isolate", Reason: "maintenance"}
	expectFileResponse(t, f.json("POST", gpuAdminPath, member, req), 7, nil)
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, req), 0, nil)
	req.Action = "release"
	req.Confirm = true
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, req), 7, nil)
	var nodes []service.GPUNode
	expectFileResponse(t, f.call("GET", gpuAdminPath, f.admin, "", nil, nil), 0, &nodes)
	for _, n := range nodes {
		if n.ID == node && n.Available == 0 && n.Cards[0].Isolated && n.Cards[0].IsolationReason == "maintenance" {
			return
		}
	}
	t.Fatal(nodes)
}

func TestGPUVerificationExcludesOtherAdmissions(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	path := filepath.Join(t.TempDir(), "probe.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	t.Setenv("MEDAI_GPU_VERIFIER_SOCKET", path)
	req := service.GPUOperation{NodeID: node, UUID: verifyUUID, Action: "verify", Reason: "repair"}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- f.json("POST", gpuAdminPath, f.admin, req) }()
	l.SetDeadline(time.Now().Add(5 * time.Second))
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(8 * time.Second))
	conn.Write([]byte("ready\n"))
	var request service.GPUProbeRequest
	if err := json.NewDecoder(conn).Decode(&request); err != nil || request.UUID != verifyUUID || request.Attempt == "" {
		t.Fatal(request, err)
	}
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, req), 7, nil)
	inst := model.Instance{UserId: ptr(int64(1)), NodeId: ptr(int64(node)), ContainerId: ptr("stopped"), ContainerStatus: ptr("exited"), WorkDirectoryID: ptr(uint(21)), ProvisionedSpec: &model.ResourceSpec{CpuCores: 4, MemoryGb: 8, SystemDiskGb: 20}}
	if err := f.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(time.Hour)
	expectFileResponse(t, f.json("POST", "/instance/gpuQueue", f.admin, map[string]any{"action": "book", "requestId": "blocked", "instanceId": inst.ID, "gpus": 1, "startsAt": start, "endsAt": start.Add(time.Hour)}), 7, nil)
	expectFileResponse(t, f.json("POST", "/instance/switchSpec", f.admin, map[string]any{"action": "preview", "instanceId": inst.ID, "gpus": 1}), 7, nil)
	nodes, err := service.GPUInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if n.ID == node && (n.Available != 0 || n.Cards[0].State != "checking") {
			t.Fatal(n)
		}
	}
	isolate := service.GPUOperation{NodeID: node, UUID: verifyUUID, Action: "isolate", Reason: "inspection"}
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, isolate), 0, nil)
	data, err := os.ReadFile(os.Getenv("MEDAI_GPU_PROOF_FILE"))
	var proof service.GPUProof
	if err != nil || json.Unmarshal(data, &proof) != nil {
		t.Fatal(err)
	}
	proof.Cards[0].Attempt = request.Attempt
	proof.Cards[0].PassedAt = time.Now().UTC()
	proof.Cards[0].ExpiresAt = proof.Cards[0].PassedAt.Add(24 * time.Hour)
	writeGPUFixture(t, "", proof)
	refreshGPUProbeSample(t, conn)
	expectFileResponse(t, <-done, 0, nil)
	isolate.Action = "release"
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, isolate), 7, nil)
	isolate.Confirm = true
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, isolate), 0, nil)
	expectFileResponse(t, f.json("POST", "/instance/gpuQueue", f.admin, map[string]any{"action": "book", "requestId": "allowed", "instanceId": inst.ID, "gpus": 1, "startsAt": start, "endsAt": start.Add(time.Hour)}), 0, nil)
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, req), 7, nil)
}

func TestGPUVerifierOfflineBlocksOldProof(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	t.Setenv("MEDAI_GPU_VERIFIER_SOCKET", filepath.Join(t.TempDir(), "offline.sock"))
	req := service.GPUOperation{NodeID: node, UUID: verifyUUID, Action: "verify", Reason: "check"}
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, req), 7, nil)
	nodes, err := service.GPUInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if n.ID == node && n.Reason == "" && n.Available == 0 && n.Cards[0].State == "failed" && n.Cards[0].ProbeFailure != "" && n.Cards[1].Verification == "expired" {
			return
		}
	}
	t.Fatal(nodes)
}
