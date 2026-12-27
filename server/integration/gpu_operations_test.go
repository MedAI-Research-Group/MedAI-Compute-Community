package integration

import (
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

const gpuAdminPath = "/instance/gpuInventory"
const verifyUUID = "GPU-12345678-aaaa-aaaa-aaaa-123456789abc"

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
	conn.Write([]byte("passed\n"))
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
