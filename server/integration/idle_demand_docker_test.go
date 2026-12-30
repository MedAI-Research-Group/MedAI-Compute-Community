package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpustatus"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/google/uuid"
)

const demandDevice = "GPU-12345678-aaaa-aaaa-aaaa-123456789abc"

// The CPU runner lacks NVIDIA hardware. Only advertise the runtime and attach
// a UUID to the original container's real inspect response. Forward every
// lifecycle operation, export, copy, process and stats request unchanged.
func demandDockerGPU(t *testing.T, source string, stage *atomic.Int32) <-chan time.Time {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "gpu.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan time.Time, 1)
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", "/var/run/docker.sock")
	}}
	proxy := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite:   func(r *httputil.ProxyRequest) { r.Out.URL.Scheme = "http"; r.Out.URL.Host = "localhost" },
		ModifyResponse: func(r *http.Response) error {
			path := r.Request.URL.Path
			for i, suffix := range []string{"/stats", "/changes", "/export", "/containers/create", "/containers/" + source + "/stop", "/archive"} {
				if strings.HasSuffix(path, suffix) && int32(i+1) > stage.Load() {
					stage.Store(int32(i + 1))
				}
			}
			info := strings.HasSuffix(path, "/info")
			if r.StatusCode != http.StatusOK || !info && !strings.HasSuffix(path, "/containers/"+source+"/json") {
				return nil
			}
			defer r.Body.Close()
			var doc map[string]any
			decoder := json.NewDecoder(r.Body)
			decoder.UseNumber()
			if err := decoder.Decode(&doc); err != nil {
				return err
			}
			if info {
				doc["Runtimes"].(map[string]any)["nvidia"] = map[string]any{}
			} else {
				doc["HostConfig"].(map[string]any)["DeviceRequests"] = []any{map[string]any{"Driver": "nvidia", "DeviceIDs": []string{demandDevice}, "Capabilities": [][]string{{"gpu"}}}}
				state := doc["State"].(map[string]any)
				if state["Status"] == "exited" {
					at, err := time.Parse(time.RFC3339Nano, state["FinishedAt"].(string))
					if err != nil {
						return err
					}
					select {
					case stopped <- at:
					default:
					}
				}
			}
			data, err := json.Marshal(doc)
			if err != nil {
				return err
			}
			r.Body = io.NopCloser(bytes.NewReader(data))
			r.ContentLength = int64(len(data))
			r.Header.Set("Content-Length", strconv.Itoa(len(data)))
			return nil
		},
	}
	server := &http.Server{Handler: proxy}
	go server.Serve(ln)
	t.Cleanup(func() { server.Close(); transport.CloseIdleConnections() })
	t.Setenv("MEDAI_ENGINE_SOCKET", socket)
	return stopped
}

func TestIdleDemandDocker(t *testing.T) {
	if os.Getenv("MEDAI_TEST_SYSTEM_DISK") != "supported" {
		t.Skip("requires disposable Docker with XFS quotas")
	}
	tag := os.Getenv("MEDAI_TEST_SSH_DOCKER_IMAGE")
	sandbox, err := os.Getwd()
	if err != nil || filepath.Dir(sandbox) != "/tmp" || !strings.HasPrefix(sandbox, "/tmp/medai-docker.") || tag == "" || os.Getenv("MEDAI_TEST_ISOLATED_NETWORK") != "1" || os.Getenv("DOCKER_HOST") != "unix:///var/run/docker.sock" || strings.TrimSpace(dockerOutput(t, "info", "--format", "{{.DockerRootDir}}")) != filepath.Join(sandbox, "data") {
		t.Fatal("requires isolated disposable Docker runner")
	}
	for _, name := range []string{"switch", "protected", "expired", "borrowed", "rejected", "admin", "host"} {
		t.Run(name, func(t *testing.T) { checkIdleDemandDocker(t, tag, name) })
	}
}

func checkIdleDemandDocker(t *testing.T, tag, scenario string) {
	protected := scenario == "protected"
	f := newFileFixture(t)
	root := os.Getenv("MEDAI_TEST_PROJECT_ROOT")
	if root != filepath.Join(filepath.Dir(os.TempDir()), "data/medai-quota-test") {
		t.Fatal("missing isolated XFS project root")
	}
	for _, key := range []string{"EVAL_WORKSPACE_ROOT", "EVAL_DATASETS_ROOT"} {
		dir, err := os.MkdirTemp(root, "idle-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.RemoveAll(dir); err != nil {
				t.Error(err)
			}
		})
		t.Setenv(key, dir)
	}
	t.Setenv("MEDAI_PROJECT_QUOTA", "1")
	login := f.memberLogin(t)
	owner, original := login(1)
	var applicant uint
	var requester string
	if scenario == "admin" {
		applicant, requester = f.tokenFor(t, system.MedAIAdminAuthority)
	} else {
		applicant, requester = login(2)
	}
	_, admin := f.tokenFor(t, system.MedAIAdminAuthority)
	node := computenode.ComputeNode{Name: ptr("isolated"), DockerAddress: ptr("unix:///var/run/docker.sock"), UseTls: ptr(false), IsOnShelf: ptr(true), Cpu: ptr(int64(48)), Memory: ptr(int64(128)), SystemDisk: ptr(int64(3))}
	image := imageregistry.ImageRegistry{Name: ptr("isolated"), Address: &tag, IsOnShelf: ptr(true)}
	for _, row := range []any{&node, &image} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	create := func(id uint, token string) model.Instance {
		t.Helper()
		limit := map[string]int{"instances": 1, "running": 1, "cpu": 12, "memoryGiB": 24, "gpu": 1}
		expectFileResponse(t, f.json("PUT", quotaURL, admin, map[string]any{"ownerId": id, "limit": limit}), 0, nil)
		expectFileResponse(t, f.json("PUT", "/instance/systemDisk", admin, map[string]any{"ownerId": id, "limitGiB": 1}), 0, nil)
		expectFileResponse(t, f.json("PUT", "/instance/storageQuota", admin, map[string]any{"kind": "workspace", "ownerId": id, "limitGiB": 1}), 0, nil)
		body := map[string]any{"name": "idle-" + uuid.NewString()[:12], "creationRequestId": uuid.NewString(), "imageId": image.ID, "nodeId": node.ID, "specMode": "custom", "customCpuCores": 1, "customMemoryGb": 1, "customSystemDiskGb": 1}
		var result struct{ ID uint }
		expectFileResponse(t, f.json("POST", "/instance/createInstance", token, body), 0, &result)
		var inst model.Instance
		if err := f.db.First(&inst, result.ID).Error; err != nil {
			t.Fatal(err)
		}
		cid := *inst.ContainerId
		t.Cleanup(func() {
			ids := strings.Fields(dockerOutput(t, "ps", "-aq", "--no-trunc", "--filter", "label=medai.switch.previous="+cid))
			if strings.TrimSpace(dockerOutput(t, "ps", "-aq", "--filter", "id="+cid)) != "" {
				ids = append(ids, cid)
			}
			if len(ids) > 0 {
				dockerOutput(t, append([]string{"rm", "-f"}, ids...)...)
			}
		})
		return inst
	}
	source := create(owner, original)
	target := create(applicant, requester)
	id := *source.ContainerId
	dockerOutput(t, "exec", id, "sh", "-ec", "echo 'marker = 37' >/tmp/environment.py; echo checkpoint >/data/state; sync")
	var stage atomic.Int32
	stopped := demandDockerGPU(t, id, &stage)
	node.GpuCount, node.GpuName, node.MemoryCapacity = ptr(int64(1)), ptr("L20"), ptr(int64(45))
	source.GPUDeviceIDs = []string{demandDevice}
	source.ProvisionedSpec.GpuCount, source.CustomGpuCount = 1, 1
	source.ProvisionedSpec.GpuModel, source.CustomGpuModel = "L20", "L20"
	for _, row := range []any{&node, &source} {
		if err := f.db.Save(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if scenario == "borrowed" {
		contributor, _ := login(3)
		if err := f.db.Create(&model.GPUOwnership{NodeID: node.ID, UUID: demandDevice, OwnerID: contributor, Version: 1}).Error; err != nil {
			t.Fatal(err)
		}
	}
	candidate := seedDemandIdle(t, f, &node, source)
	if scenario == "host" {
		checkHostDocker(t, f, source)
		return
	}
	var verifier *net.UnixListener
	if scenario == "expired" || scenario == "borrowed" || scenario == "rejected" || scenario == "admin" {
		verifier = expireDemandProof(t)
	}
	pythonPID := func() string {
		t.Helper()
		for _, line := range strings.Split(dockerOutput(t, "top", id, "-eo", "pid,comm"), "\n") {
			if fields := strings.Fields(line); len(fields) == 2 && fields[1] == "python3" {
				return fields[0]
			}
		}
		t.Fatal("missing protected Python process")
		return ""
	}
	var pid string
	if protected {
		dockerOutput(t, "exec", "-d", id, "python3", "-c", "import time; time.sleep(300)")
		pid = pythonPID()
	}
	const queue = "/instance/gpuQueue"
	join := map[string]any{"action": "join", "requestId": "idle-demand", "instanceId": target.ID, "gpus": 1, "idleCandidate": candidate}
	if scenario == "borrowed" {
		join["allowBorrow"] = true
	}
	expectFileResponse(t, f.json("POST", queue, requester, join), 0, nil)
	var report struct{ Requests []model.GPURequest }
	expectFileResponse(t, f.call("GET", queue, requester, "", nil, nil), 0, &report)
	if len(report.Requests) != 1 || !report.Requests[0].Mine || report.Requests[0].InstanceID != target.ID {
		t.Fatal("expected one request for the applicant's instance")
	}
	request := report.Requests[0]
	var decision model.GPURequest
	if err := f.db.First(&decision, request.ID).Error; err != nil {
		t.Fatal(err)
	}
	t.Logf("demand-check %s %s %d", request.Status, decision.IdleDecision, stage.Load())
	var detail struct {
		ContainerId, ContainerStatus string
		ActualGPUDeviceIDs           []string
		Spec                         *model.ResourceSpec
	}
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/findInstance?ID=%d", source.ID), original, "", nil, nil), 0, &detail)
	if detail.ContainerStatus != "running" || detail.Spec == nil {
		t.Fatal("original workspace unavailable")
	}
	if protected {
		if request.Status != "queued" || request.HeldAt != nil || detail.ContainerId != id || detail.Spec.GpuCount != 1 || !slices.Equal(detail.ActualGPUDeviceIDs, []string{demandDevice}) {
			t.Fatal("protected instance lost its device or request left queue", request.Status)
		}
		if pythonPID() != pid {
			t.Fatal("protected process was replaced")
		}
		return
	}
	select {
	case released := <-stopped:
		if verifier != nil {
			if request.Status != "queued" || request.HeldAt != nil || decision.IdleDecision != "gpu_returned" || detail.Spec.GpuCount != 0 || detail.ContainerId == id {
				t.Fatal("expired GPU must be returned but unavailable before verification")
			}
			checkDemandNotices(t, f, requester, "queue", "已到号", 0)
			request = finishDemandProbe(t, f, verifier, request.ID, scenario != "rejected")
			if scenario == "rejected" {
				if err := service.ProcessQueue(t.Context()); err != nil {
					t.Fatal(err)
				}
				if err := f.db.First(&request, request.ID).Error; err != nil || request.Status != "queued" || request.HeldAt != nil {
					t.Fatal("failed verification released capacity", err)
				}
				checkDemandNotices(t, f, requester, "queue", "已到号", 0)
				checkDemandNotices(t, f, original, "idle", "因其他成员申请用卡", 1)
				return
			}
		}
		if request.Status != "held" || request.HeldAt == nil || request.HeldAt.Before(released) {
			t.Fatal("expected hold after Docker release", request.Status, request.HeldAt, released)
		}
	default:
		t.Fatal("source release was never confirmed by Docker inspect")
	}
	if err := service.RecoverSwitches(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := service.ProcessQueue(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkDemandNotices(t, f, original, "idle", fmt.Sprintf("实例 #%d 于 ", source.ID), 1)
	checkDemandNotices(t, f, original, "idle", "因其他成员申请用卡", 1)
	checkDemandNotices(t, f, requester, "queue", "已到号", 1)
	checkDemandAudit(t, f, admin, source.ID, owner, request.ID, "success", "gpu_returned")
	checkDemandUsage(t, f, original, owner, source.ID, request.HeldAt)
	checkDemandUsage(t, f, requester, applicant, target.ID, nil)
	next := detail.ContainerId
	if next == "" || next == id || detail.Spec.GpuCount != 0 || len(detail.ActualGPUDeviceIDs) != 0 {
		t.Fatal("expected CPU replacement")
	}
	state := strings.TrimSpace(dockerOutput(t, "inspect", "-f", "{{.State.Status}} {{if .HostConfig.DeviceRequests}}gpu{{else}}cpu{{end}} {{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}", next))
	if state != "running cpu 4000000000 8589934592" {
		t.Fatal("unexpected Docker CPU specification", state)
	}
	dockerOutput(t, "exec", next, "python3", "-c", `import os, runpy, pathlib
assert os.environ["NVIDIA_VISIBLE_DEVICES"] == "void"
assert runpy.run_path("/tmp/environment.py")["marker"] == 37
for name, expected in [("/tmp/environment.py", "marker = 37"), ("/data/state", "checkpoint")]:
    path = pathlib.Path(name)
    assert path.read_text().strip() == expected
    path.write_text("resumed")
    assert path.read_text() == "resumed"`)
}

func expireDemandProof(t *testing.T) *net.UnixListener {
	t.Helper()
	path := filepath.Join(os.TempDir(), "return-probe.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	t.Setenv("MEDAI_GPU_VERIFIER_SOCKET", path)
	t.Setenv("MEDAI_GPU_AUTO_VERIFY", "true")
	proof := demandProof(t)
	proof.Cards[0].PassedAt = time.Now().UTC().Add(-25 * time.Hour)
	proof.Cards[0].ExpiresAt = proof.Cards[0].PassedAt.Add(24 * time.Hour)
	writeGPUFixture(t, "", proof)
	if err := service.RefreshDashboardGPUs(t.Context()); err != nil {
		t.Fatal(err)
	}
	card := service.DashboardGPUs().Devices[demandDevice]
	if !card.Requestable || !card.NeedsVerification {
		t.Fatal("expired card is missing from dashboard applications")
	}
	return l
}

func demandProof(t *testing.T) service.GPUProof {
	t.Helper()
	raw, err := os.ReadFile(os.Getenv("MEDAI_GPU_PROOF_FILE"))
	var proof service.GPUProof
	if err != nil || json.Unmarshal(raw, &proof) != nil || len(proof.Cards) != 1 {
		t.Fatal("missing GPU fixture", err)
	}
	return proof
}

// Emulate only the GPU verifier's socket and proof. The real queue must start
// this handshake itself and must not expose capacity before the reply.
func finishDemandProbe(t *testing.T, f fileFixture, l *net.UnixListener, id uint, pass bool) model.GPURequest {
	t.Helper()
	l.SetDeadline(time.Now().Add(5 * time.Second))
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintln(conn, "ready")
	var probe service.GPUProbeRequest
	if err := json.NewDecoder(conn).Decode(&probe); err != nil || probe.UUID != demandDevice || probe.Attempt == "" {
		t.Fatal("missing automatic verification", err)
	}
	proof := demandProof(t)
	card := &proof.Cards[0]
	card.Attempt, card.PassedAt = probe.Attempt, time.Now().UTC()
	card.ExpiresAt = card.PassedAt.Add(24 * time.Hour)
	// Even a fresh file must not admit a member without a successful reply.
	writeGPUFixture(t, "", proof)
	if err := service.ProcessQueue(t.Context()); err != nil {
		t.Fatal(err)
	}
	var request model.GPURequest
	if err := f.db.First(&request, id).Error; err != nil || request.Status != "queued" || request.HeldAt != nil {
		t.Fatal("premature hold during verification", err)
	}
	if pass {
		refreshGPUProbeSample(t, conn)
	} else {
		conn.Close()
	}
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		var control model.GPUControl
		if err := f.db.Where("attempt = ?", probe.Attempt).First(&control).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.db.First(&request, id).Error; err != nil {
			t.Fatal(err)
		}
		if pass && control.VerifiedAttempt == probe.Attempt && request.Status == "held" ||
			!pass && control.Probe == "failed" {
			return request
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("automatic verification did not reach expected queue state")
	return request
}

// Seed synthetic GPU verification, readings and historical observations.
// Keep the actual Docker boot, task list, CPU counters and block IO baseline.
func seedDemandIdle(t *testing.T, f fileFixture, node *computenode.ComputeNode, source model.Instance) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("MEDAI_IMAGE_REPORT_DIR", dir)
	t.Setenv("MEDAI_GPU_PROOF_FILE", filepath.Join(dir, "proof"))
	inventory := filepath.Join(dir, "inventory")
	t.Setenv("MEDAI_GPU_INVENTORY_FILE", inventory)
	id := *source.ContainerId
	digest := strings.TrimSpace(dockerOutput(t, "inspect", "-f", "{{.Image}}", id))
	engine := strings.TrimSpace(dockerOutput(t, "info", "--format", "{{.ID}}"))
	env := service.GPUEnvironment{NodeID: node.ID, EngineID: engine, Generation: "test-generation", Driver: "580", Runtime: "1.1", Image: digest, Policy: "v1"}
	now := time.Now().UTC()
	writeGPUFixture(t, ".environment", env)
	writeGPUFixture(t, "", service.GPUProof{GPUEnvironment: env, CheckedAt: now, CPUIsolated: true, Cards: []service.GPUCardProof{{GPUEnvironment: env, UUID: demandDevice, Result: "passed", PassedAt: now, ExpiresAt: now.Add(time.Hour)}}})
	report := fmt.Sprintf(`{"digest":%q,"status":"passed","checkedAt":%q,"nodeId":%d,"python":"3","cuda":"12","pytorch":"2","monai":"1"}`, digest, now.Format(time.RFC3339), node.ID)
	if err := os.WriteFile(filepath.Join(dir, strings.TrimPrefix(digest, "sha256:")+".json"), []byte(report), 0600); err != nil {
		t.Fatal(err)
	}
	stats, err := new(service.DockerService).GetContainerStats(t.Context(), node, id, false)
	if err != nil {
		t.Fatal(err)
	}
	stats.GPUDevices, stats.GPUUtilization, stats.GPUMemorySizeGB = 1, ptr(0.0), 45
	sample := service.SampleActivity(t.Context(), node, id, 1, stats)
	if sample.Run == "" || sample.CPUTime == nil || sample.CPU == nil || *sample.CPU >= 1 || sample.IO == nil || sample.Tasks == nil || *sample.Tasks || sample.GPUState != "available" {
		t.Fatalf("incomplete or busy Docker baseline: %+v", sample)
	}
	if err := os.WriteFile(inventory, []byte("0, "+demandDevice+", NVIDIA L20, 0, 46068, 0, 30, 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Keep the simulated host collector live while real container checks run.
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case at := <-tick.C:
				if err := os.Chtimes(inventory, at, at); err != nil {
					t.Error(err)
					return
				}
			}
		}
	}()
	t.Cleanup(func() { cancel(); <-done })
	activity := model.Activity{InstanceID: source.ID, OwnerID: uint(*source.UserId), ContainerID: id}
	for i := 61; i >= 0; i-- {
		s := sample
		s.At = sample.At.Add(-time.Duration(i) * 30 * time.Second)
		activity.History = append(activity.History, s)
		if err := service.RecordGPUUsage(t.Context(), source, s); err != nil {
			t.Fatal(err)
		}
	}
	activity.QuietSince = &activity.History[0].At
	if err := f.db.Save(&activity).Error; err != nil {
		t.Fatal(err)
	}
	var allocation model.GPUAllocation
	if err := f.db.Where("instance_id = ? AND released_at IS NULL", source.ID).First(&allocation).Error; err != nil {
		t.Fatal(err)
	}
	if allocation.WorkspaceID != "1" || allocation.Device != demandDevice {
		t.Fatal("missing member workspace or GPU")
	}
	if err := service.RefreshDashboardGPUs(t.Context()); err != nil {
		t.Fatal(err)
	}
	return gpustatus.CandidateToken(allocation, sample.Run)
}
