package integration

import (
	"encoding/json"
	"fmt"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGPUQueue(t *testing.T) {
	f := newFileFixture(t)
	const endpoint = "/instance/gpuQueue"
	var policy struct {
		Policy struct{ FairHours int }
		Admin  bool
	}
	expectFileResponse(t, f.call("GET", endpoint, f.admin, "", nil, nil), 0, &policy)
	if !policy.Admin || policy.Policy.FairHours == 0 {
		t.Fatal(policy)
	}
	_, member := f.tokenFor(t, 9002)
	expectFileResponse(t, f.json("POST", endpoint, member, map[string]any{"action": "policy", "requestId": "deny", "policy": map[string]int{"fairHours": 2, "starveMinutes": 15, "maxCards": 2}}), 7, nil)
}
func mockGPUNode(t *testing.T, f fileFixture, overrides ...func(http.ResponseWriter, *http.Request) bool) uint {
	t.Helper()
	const expired = "GPU-12345678-aaaa-aaaa-aaaa-123456789abd"
	const uuid = "GPU-12345678-aaaa-aaaa-aaaa-123456789abc"
	dir := t.TempDir()
	socket := filepath.Join(dir, "docker.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDAI_ENGINE_SOCKET", socket)
	for env, content := range map[string]string{
		"MEDAI_GPU_INVENTORY_FILE": "1, " + uuid + ", NVIDIA L20, 0, 46068, 0, 30, 0\n0, " + expired + ", NVIDIA L20, 0, 46068, 0, 30, 0\n",
		"MEDAI_GPU_PROOF_FILE":     "",
	} {
		path := filepath.Join(dir, env)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(env, path)
	}
	digest := strings.Repeat("a", 64)
	daemon := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		for _, handle := range overrides {
			if handle(w, r) {
				return
			}
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.45")
		case strings.HasSuffix(r.URL.Path, "/info"):
			fmt.Fprint(w, `{"ID":"test-engine","DefaultRuntime":"runc","Runtimes":{"nvidia":{}}}`)
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			fmt.Fprint(w, "[]")
		case strings.Contains(r.URL.Path, "/containers/switch-shell"):
			id := filepath.Base(filepath.Dir(r.URL.Path))
			switch filepath.Base(r.URL.Path) {
			case "json":
				fmt.Fprintf(w, `{"Id":%q,"Image":"sha256:%s","Path":"sleep","Args":["infinity"],"State":{"Status":"running","Running":true,"Pid":42,"StartedAt":"fixture-boot"},"HostConfig":{"RestartPolicy":{"Name":"no"}}}`, id, digest)
			case "top":
				rows := [][]string{{"42", "1", "S", "sleep", "sleep infinity"}, {"43", "1", "Ss+", "bash", "/bin/bash -l"}}
				if id == "switch-shell-busy" {
					rows = append(rows, []string{"44", "1", "S+", "python3", "python3 private-marker.py"})
				}
				for i, row := range rows {
					switch r.URL.Query().Get("ps_args") {
					case "-eo pid,ppid,comm":
						rows[i] = []string{row[0], row[1], row[3]}
					case "-eo pid,ppid,comm,args":
						rows[i] = []string{row[0], row[1], row[3], row[4]}
					}
				}
				json.NewEncoder(w).Encode(map[string]any{"Processes": rows})
			case "stats":
				fmt.Fprint(w, `{"cpu_stats":{"cpu_usage":{"total_usage":1}},"blkio_stats":{"io_service_bytes_recursive":[]}}`)
			default:
				http.NotFound(w, r)
			}
		case strings.HasSuffix(r.URL.Path, "/containers/idle-cpu/json"):
			fmt.Fprintf(w, `{"Id":"idle-cpu","Image":"sha256:%s","Path":"sleep","Args":["infinity"],"State":{"Status":"running","Running":true,"Pid":42,"StartedAt":"fixture-boot"},"HostConfig":{"RestartPolicy":{"Name":"no"}}}`, digest)
		case strings.HasSuffix(r.URL.Path, "/containers/idle-cpu/top"):
			fmt.Fprint(w, `{"Processes":[["42","1","sleep"]]}`)
		case strings.HasSuffix(r.URL.Path, "/containers/idle-cpu/stats"):
			fmt.Fprint(w, `{"cpu_stats":{"cpu_usage":{"total_usage":1}},"blkio_stats":{"io_service_bytes_recursive":[]}}`)
		case strings.HasSuffix(r.URL.Path, "/json"):
			fmt.Fprintf(w, `{"Id":%q,"Image":"sha256:%s","State":{"Status":"exited"},"HostConfig":{"RestartPolicy":{"Name":"no"}}}`, filepath.Base(filepath.Dir(r.URL.Path)), digest)
		default:
			http.NotFound(w, r)
		}
	})}
	go daemon.Serve(ln)
	t.Cleanup(func() { daemon.Close() })
	node := computenode.ComputeNode{UseTls: ptr(false), Cpu: ptr(int64(48)), Memory: ptr(int64(128)), GpuCount: ptr(int64(2)), GpuName: ptr("L20"), MemoryCapacity: ptr(int64(45)), IsOnShelf: ptr(true), DockerAddress: ptr("unix:///var/run/docker.sock")}
	if err := f.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	env := service.GPUEnvironment{NodeID: node.ID, EngineID: "test-engine", Generation: "test-generation", Driver: "580", Runtime: "1.1", Image: "sha256:" + digest, Policy: "v1"}
	now := time.Now().UTC()
	proof := service.GPUProof{GPUEnvironment: env, CheckedAt: now, CPUIsolated: true, Cards: []service.GPUCardProof{{GPUEnvironment: env, UUID: uuid, Result: "passed", PassedAt: now, ExpiresAt: now.Add(24 * time.Hour)}}}
	proof.Cards = append(proof.Cards, service.GPUCardProof{GPUEnvironment: env, UUID: expired, Result: "passed", PassedAt: now.Add(-24 * time.Hour), ExpiresAt: now})
	writeGPUFixture(t, ".environment", env)
	writeGPUFixture(t, "", proof)
	t.Setenv("MEDAI_IMAGE_REPORT_DIR", dir)
	report := fmt.Sprintf(`{"digest":"sha256:%s","status":"passed","checkedAt":"2026-01-01T00:00:00Z","nodeId":%d,"python":"3","cuda":"12","pytorch":"2","monai":"1"}`, digest, node.ID)
	if err := os.WriteFile(filepath.Join(dir, digest+".json"), []byte(report), 0600); err != nil {
		t.Fatal(err)
	}
	return node.ID
}
func TestGPUQueueReservation(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	const path = "/instance/gpuQueue"
	type body = map[string]any
	setup := func(id uint, owner int64) {
		inst := model.Instance{UserId: ptr(owner), NodeId: ptr(int64(node)), ContainerId: ptr(fmt.Sprint(id)), ContainerStatus: ptr("exited"), WorkDirectoryID: &id, ProvisionedSpec: &model.ResourceSpec{SystemDiskGb: 20, CpuCores: 4, MemoryGb: 8}}
		inst.ID = id
		if err := f.db.Create(&inst).Error; err != nil {
			t.Fatal(err)
		}
	}
	setup(21, 1)
	other, token := f.tokenFor(t, 888)
	setup(22, int64(other))
	start := time.Now().UTC().Add(time.Hour)
	book := body{"action": "book", "requestId": "first", "instanceId": 21, "gpus": 1, "startsAt": start, "endsAt": start.Add(time.Hour)}
	post := func(user string, in body, want int) {
		t.Helper()
		rec := f.json("POST", path, user, in)
		t.Logf("%v -> %s", in, rec.Body.String())
		expectFileResponse(t, rec, want, nil)
	}
	post(f.admin, book, 0)
	post(f.admin, book, 0)
	book["requestId"] = "second"
	book["instanceId"] = 22
	post(token, book, 7)
	book["waitlist"] = true
	post(token, book, 0)
	if err := service.ProcessQueue(t.Context()); err != nil {
		t.Fatal(err)
	}
	var standby model.GPURequest
	if err := f.db.Where("owner_id = ? AND status = ?", other, "queued").First(&standby).Error; err != nil || standby.HeldAt != nil {
		t.Fatal(standby, err)
	}
	book["action"] = "update"
	book["requestId"] = "reschedule"
	book["id"] = standby.ID
	book["version"] = standby.Version
	book["waitlist"] = false
	book["startsAt"] = start.Add(time.Hour)
	book["endsAt"] = start.Add(2 * time.Hour)
	post(token, book, 0)
	read := func() []model.GPURequest {
		var data struct{ Requests []model.GPURequest }
		expectFileResponse(t, f.call("GET", path, f.admin, "", nil, nil), 0, &data)
		return data.Requests
	}
	rows := read()
	if len(rows) != 2 || rows[0].Status != "booked" {
		t.Fatal(rows)
	}
	for i, r := range rows {
		post(f.admin, body{"action": "cancel", "requestId": fmt.Sprint("cancel", i), "id": r.ID, "version": r.Version}, 0)
	}
	post(f.admin, body{"action": "join", "requestId": "free", "instanceId": 21, "gpus": 1}, 7)
	file := os.Getenv("MEDAI_GPU_INVENTORY_FILE")
	idle, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(strings.Replace(string(idle), "L20, 0,", "L20, 1024,", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	post(f.admin, body{"action": "join", "requestId": "join", "instanceId": 21, "gpus": 1}, 0)
	post(token, body{"action": "join", "requestId": "join", "instanceId": 22, "gpus": 1}, 0)
	if err := os.WriteFile(file, idle, 0600); err != nil {
		t.Fatal(err)
	}
	if err := service.ProcessQueue(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows = read()
	if len(rows) != 4 || rows[0].Status != "held" || rows[1].Status != "queued" || rows[0].Deadline.Sub(*rows[0].HeldAt) != 10*time.Minute {
		t.Fatalf("expected one hold: %+v", rows)
	}
	// A verifier cannot take a held device, even while it is idle in Docker.
	verify := service.GPUOperation{NodeID: node, UUID: verifyUUID, Action: "verify", Reason: "held"}
	if msg := expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, verify), 7, nil); !strings.Contains(msg, "预留") {
		t.Fatal(msg)
	}
	post(f.admin, body{"action": "cancel", "requestId": "release", "id": rows[0].ID, "version": rows[0].Version}, 0)
	if err := service.ProcessQueue(t.Context()); err != nil {
		t.Fatal(err)
	}
	next := read()[0]
	if next.Status != "held" || next.InstanceID != 22 || next.Mine {
		t.Fatal(next)
	}
	post(token, body{"action": "cancel", "requestId": "drop", "id": next.ID, "version": next.Version}, 0)
	gate := make(chan struct{})
	codes := make(chan int, 2)
	for id, user := range map[int]string{21: f.admin, 22: token} {
		go func() {
			<-gate
			rec := f.json("POST", path, user, body{"action": "book", "requestId": "race", "instanceId": id, "gpus": 1, "startsAt": start, "endsAt": start.Add(time.Hour)})
			var response struct{ Code int }
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &response) != nil {
				codes <- -1
				return
			}
			codes <- response.Code
		}()
	}
	close(gate)
	a, b := <-codes, <-codes
	if !((a == 0 && b == 7) || (a == 7 && b == 0)) {
		t.Fatalf("reservation race returned %d, %d", a, b)
	}
	rows = read()
	if rows[0].Status != "booked" || rows[1].Status == "booked" {
		t.Fatal(rows)
	}
}

func writeGPUFixture(t *testing.T, suffix string, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(os.Getenv("MEDAI_GPU_PROOF_FILE")+suffix, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestGPUInventoryMigration(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	_, member := f.memberLogin(t)(1)
	read := func(want int64, paused bool) {
		t.Helper()
		var nodes []service.GPUNode
		expectFileResponse(t, f.call("GET", "/instance/gpuInventory", f.admin, "", nil, nil), 0, &nodes)
		var found bool
		for _, n := range nodes {
			if n.ID == node {
				found = true
				if n.Available != want || (n.Reason != "") != paused {
					t.Fatalf("admin: %+v", n)
				}
			}
		}
		if !found {
			t.Fatal("missing node")
		}
		var report struct {
			Capacity *struct {
				Available int64
				Paused    bool
			}
		}
		rec := f.call("GET", "/instance/gpuQueue", member, "", nil, nil)
		expectFileResponse(t, rec, 0, &report)
		if report.Capacity == nil || report.Capacity.Available != want || report.Capacity.Paused != paused || strings.Contains(rec.Body.String(), "GPU-12345678") || strings.Contains(rec.Body.String(), "test-engine") {
			t.Fatal(rec.Body.String())
		}
	}
	read(1, false)
	socket := os.Getenv("MEDAI_ENGINE_SOCKET")
	t.Setenv("MEDAI_ENGINE_SOCKET", filepath.Join(t.TempDir(), "offline.sock"))
	read(0, true)
	t.Setenv("MEDAI_ENGINE_SOCKET", socket)
	read(1, false)
	path := os.Getenv("MEDAI_GPU_PROOF_FILE")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var p service.GPUProof
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("test-engine cpu-isolated "+p.Cards[0].UUID), 0600); err != nil {
		t.Fatal(err)
	}
	read(0, true)
	p.Cards[0].Result = "failed"
	writeGPUFixture(t, "", p)
	read(0, false)
	p.Cards[0].Result = "passed"
	writeGPUFixture(t, "", p)
	read(1, false)
	p.Generation = "recreated"
	writeGPUFixture(t, ".environment", p.GPUEnvironment)
	read(0, true)
}

func TestGPUInventoryAdmission(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	svc := service.InstanceService{}
	candidates := func(count int64, want int) {
		t.Helper()
		in := model.Instance{UserId: ptr(int64(1)), SpecMode: model.SpecCustom, CustomSpec: model.CustomSpec{CustomCpuCores: 4, CustomMemoryGb: 8, CustomGpuCount: count}}
		nodes, err := svc.GetAvailableNodes(t.Context(), in, service.SchedulingRequestMeta{})
		if err != nil || len(nodes) != want || want == 1 && nodes[0].AvailableGpu != count {
			t.Fatalf("requested %d, nodes %+v, %v", count, nodes, err)
		}
	}
	candidates(1, 1)
	candidates(2, 0)
	inst := model.Instance{UserId: ptr(int64(1)), NodeId: ptr(int64(node)), ContainerId: ptr("stopped"), ContainerStatus: ptr("exited"), ProvisionedSpec: &model.ResourceSpec{CpuCores: 4, MemoryGb: 8}}
	if err := f.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	var preview service.SwitchPreview
	body := map[string]any{"action": "preview", "instanceId": inst.ID, "gpus": 1}
	expectFileResponse(t, f.json("POST", "/instance/switchSpec", f.admin, body), 0, &preview)
	body["action"], body["token"] = "cancel", preview.Token
	defer func() { expectFileResponse(t, f.json("POST", "/instance/switchSpec", f.admin, body), 0, nil) }()
	nodes, err := service.GPUInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if n.ID == node && len(n.Cards) == 2 && n.Available == 0 && n.Cards[0].State == "reserved" && n.Cards[1].Verification == "expired" {
			return
		}
	}
	t.Fatalf("switch did not reserve the eligible UUID: %+v", nodes)
}
