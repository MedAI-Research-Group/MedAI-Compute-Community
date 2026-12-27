package integration

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// Use the disposable XFS runner for real project IDs and Unix ownership.
func TestGPUDispatch(t *testing.T) {
	root := os.Getenv("MEDAI_TEST_PROJECT_ROOT")
	if root == "" {
		t.Skip("requires disposable project-quota filesystem")
	}
	if !strings.HasPrefix(root, "/tmp/medai-docker.") || !strings.HasSuffix(root, "/data/medai-quota-test") || filepath.Clean(root) != root || os.Getenv("MEDAI_TEST_ISOLATED_NETWORK") != "1" || os.Getenv("MEDAI_TEST_SYSTEM_DISK") != "supported" {
		t.Fatal("expected disposable XFS runner")
	}
	t.Run("single", func(t *testing.T) {
		f, e := dispatchFixture(t, 1)
		m := f.members[0]
		run := submitDispatch(t, f, m, 1)
		f.tick(t)
		f.request(t, m, "queued")
		f.free(t, 1)
		finishDispatch(t, f, e, m, run, 1)
		checkDispatchUsage(t, f, m, 1)
	})
	t.Run("startup_failure", func(t *testing.T) {
		f, e := dispatchFixture(t, 1)
		m := f.members[0]
		run := submitDispatch(t, f, m, 1)
		f.tick(t)
		f.request(t, m, "queued")
		e.mu.Lock()
		e.failStart = true
		e.mu.Unlock()
		f.free(t, 1)
		failedDispatch(t, f, e, m, run, 1)
	})
	t.Run("approved_dual", func(t *testing.T) {
		f, e := dispatchFixture(t, 1)
		m := f.members[0]
		run := approveDispatch(t, f, m)
		f.free(t, 2)
		finishDispatch(t, f, e, m, run, 2)
		checkDispatchUsage(t, f, m, 2)
	})
	t.Run("second_card_lost", func(t *testing.T) {
		f, e := dispatchFixture(t, 1)
		m := f.members[0]
		run := approveDispatch(t, f, m)
		path := os.Getenv("MEDAI_GPU_INVENTORY_FILE")
		one, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		e.mu.Lock()
		e.afterCreate = func() {
			if err := os.WriteFile(path, one, 0600); err != nil {
				t.Error(err)
			}
		}
		e.mu.Unlock()
		f.free(t, 2)
		failedDispatch(t, f, e, m, run, 0)
	})
	t.Run("last_card", raceDispatch)
}

func submitDispatch(t *testing.T, f contentionFixture, m contender, cards int) model.TrainingRun {
	t.Helper()
	p, err := service.PreviewTraining(t.Context(), m.owner, m.id)
	if err != nil || p.Blocked != "" || !p.Queue {
		t.Fatal(p, err)
	}
	input := service.TrainingChange{ID: m.id, Op: "submit", Key: strings.Repeat("a", 32), Boot: p.Boot, Project: "/data", Command: "synthetic-receipt-only", Action: "keep", Experiment: "fixture", Notification: "local", Cards: cards, Minutes: 720, AllowSwitch: true}
	var run model.TrainingRun
	rec := f.json("POST", "/instance/training", m.token, input)
	expectFileResponse(t, rec, 0, &run)
	if run.Run == "" || run.Status != "queued" || run.Queue == nil {
		t.Fatal(run)
	}
	return run
}

func dispatchHistory(t *testing.T, f contentionFixture, m contender) model.TrainingRun {
	t.Helper()
	var rows []model.TrainingRun
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/training?ID=%d", m.id), m.token, "", nil, nil), 0, &rows)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	return rows[0]
}

func settleDispatch(t *testing.T, f contentionFixture) {
	t.Helper()
	for range 2 {
		f.tick(t)
		if err := service.ReconcileTraining(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func finishDispatch(t *testing.T, f contentionFixture, e *dispatchEngine, m contender, run model.TrainingRun, cards int) {
	t.Helper()
	// No browser requests between capacity returning and the durable start.
	settleDispatch(t, f)
	got := dispatchHistory(t, f, m)
	if got.Run != run.Run || got.Status != "running" || got.StartedAt == nil || got.FinishedAt != nil {
		t.Fatal(got)
	}
	if q := f.request(t, m, "started"); q.ID != run.Queue.ID {
		t.Fatal(q)
	}
	e.mu.Lock()
	e.done = true
	e.mu.Unlock()
	settleDispatch(t, f)
	got = dispatchHistory(t, f, m)
	if got.Run != run.Run || got.Status != "success" || got.FinishedAt == nil || got.Cards != cards {
		t.Fatal(got)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.starts != 1 || e.execs != 1 || e.launches != 1 || e.prefix != "medai-"+run.Run || len(e.devices) != cards {
		t.Fatalf("starts=%d execs=%d launches=%d prefix=%s devices=%v", e.starts, e.execs, e.launches, e.prefix, e.devices)
	}
	for i, id := range e.devices {
		if id != f.proof.Cards[i].UUID {
			t.Fatal(e.devices)
		}
	}
}

func dispatchFixture(t *testing.T, n int) (contentionFixture, *dispatchEngine) {
	t.Helper()
	f := newContentionFixture(t, 0)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.MkdirTemp(os.Getenv("MEDAI_TEST_PROJECT_ROOT"), "dispatch-")
	must(err)
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("EVAL_WORKSPACE_ROOT", root)
	t.Setenv("MEDAI_PROJECT_QUOTA", "1")
	key := filepath.Join(t.TempDir(), "key")
	must(os.WriteFile(key, make([]byte, 32), 0600))
	t.Setenv("MEDAI_TRAINING_KEY_FILE", key)
	e := &dispatchEngine{t: t, image: f.proof.Image, containers: map[string]*dispatchContainer{}}
	socket := filepath.Join(t.TempDir(), "engine")
	ln, err := net.Listen("unix", socket)
	must(err)
	server := &http.Server{Handler: e}
	go server.Serve(ln)
	t.Cleanup(func() { server.Close() })
	t.Setenv("MEDAI_ENGINE_SOCKET", socket)
	t.Setenv("MEDAI_NETWORK_SOCKET", socket)
	t.Setenv("MEDAI_SYSTEM_DISK_PROBE_IMAGE", e.image)
	must(f.db.Model(&computenode.ComputeNode{}).Where("id = ?", f.node).Update("system_disk", 100).Error)
	img := imageregistry.ImageRegistry{Name: ptr("fixture"), Address: &e.image, IsOnShelf: ptr(true)}
	must(f.db.Create(&img).Error)
	must(service.SetStorageLimit(t.Context(), "workspace", 0, ptr(int64(1))))
	login := f.memberLogin(t)
	for i := range n {
		owner, token := login(i + 1)
		must(service.SetSystemDiskLimit(t.Context(), owner, ptr(int64(2))))
		must(f.db.Save(&model.ComputeQuota{OwnerID: owner, ComputeAmounts: model.ComputeAmounts{Instances: 1, Running: 1, CPU: 12, MemoryGiB: 24, GPU: 1}}).Error)
		var created struct{ ID uint }
		rec := f.json("POST", "/instance/createInstance", token, map[string]any{"name": fmt.Sprintf("dispatch-%d", i), "creationRequestId": uuid.NewString(), "imageId": img.ID, "nodeId": f.node, "specMode": "custom", "customCpuCores": 4, "customMemoryGb": 8, "customSystemDiskGb": 1})
		expectFileResponse(t, rec, 0, &created)
		f.members = append(f.members, contender{owner, created.ID, token})
	}
	return f, e
}

// Only protocol receipts are produced. Neither the command nor the Git probe runs.
type dispatchContainer struct {
	container.Config
	HostConfig       container.HostConfig
	id, name, status string
}
type dispatchEngine struct {
	mu                      sync.Mutex
	t                       *testing.T
	image                   string
	containers              map[string]*dispatchContainer
	devices                 []string
	starts, execs, launches int
	prefix, target          string
	done, failStart         bool
	afterCreate             func()
}

func (e *dispatchEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	path := r.URL.Path
	suffix := func(s string) bool { return strings.HasSuffix(path, s) }
	reply := func(v any) {
		if err := json.NewEncoder(w).Encode(v); err != nil {
			e.t.Error(err)
		}
	}
	switch {
	case path == "/":
		fmt.Fprint(w, `{"ready":true,"dns":"192.0.2.53"}`)
	case suffix("/_ping"):
		w.Header().Set("API-Version", "1.45")
	case suffix("/info"):
		fmt.Fprint(w, `{"ID":"test-engine","DefaultRuntime":"runc","Runtimes":{"nvidia":{}},"Driver":"overlay2","DriverStatus":[["Backing Filesystem","xfs"]]}`)
	case suffix("/networks/medai-isolated"):
		fmt.Fprint(w, `{"Id":"net","Name":"medai-isolated","Driver":"bridge","IPAM":{"Config":[{"Subnet":"172.30.17.0/24"}]},"Options":{"com.docker.network.bridge.name":"br-medai17","com.docker.network.bridge.enable_icc":"false"}}`)
	case strings.Contains(path, "/images/") && suffix("/json"):
		fmt.Fprintf(w, `{"Id":%q,"Config":{}}`, e.image)
	case suffix("/containers/json"):
		active := []map[string]string{}
		for id, c := range e.containers {
			if c.status == "running" {
				active = append(active, map[string]string{"Id": id})
			}
		}
		reply(active)
	case suffix("/containers/create"):
		var c dispatchContainer
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			e.t.Error(err)
			http.Error(w, "bad create", 400)
			return
		}
		if c.Labels["medai-system-disk-probe"] == "true" {
			fmt.Fprint(w, `{"Id":"disk"}`)
			return
		}
		if len(c.HostConfig.Mounts) != 1 || c.HostConfig.Mounts[0].Target != "/data" {
			e.t.Error("missing workspace mount")
			http.Error(w, "invalid mount", 400)
			return
		}
		c.name, c.id, c.status = r.URL.Query().Get("name"), uuid.NewString(), "created"
		e.containers[c.id] = &c
		if len(c.HostConfig.DeviceRequests) > 0 {
			e.devices = slices.Clone(c.HostConfig.DeviceRequests[0].DeviceIDs)
			if e.afterCreate != nil {
				e.afterCreate()
			}
		}
		reply(map[string]string{"Id": c.id})
	case suffix("/containers/disk/start"), suffix("/containers/disk"):
		w.WriteHeader(204)
	case suffix("/containers/disk/wait"):
		fmt.Fprint(w, `{"StatusCode":0}`)
	case suffix("/exec/receipt/start"):
		e.launches++
		w.WriteHeader(200)
	case suffix("/exec/receipt/json"):
		fmt.Fprintf(w, `{"ID":"receipt","ContainerID":%q,"Running":%t,"ExitCode":42}`, e.target, !e.done)
	default:
		id := filepath.Base(filepath.Dir(path))
		if r.Method == "DELETE" {
			id = filepath.Base(path)
		}
		c := e.containers[id]
		if c == nil {
			e.t.Errorf("unexpected %s %s", r.Method, path)
			http.NotFound(w, r)
			return
		}
		switch {
		case suffix("/json"):
			state := map[string]any{"Status": c.status, "Running": c.status == "running"}
			if c.status == "running" {
				state["Pid"] = 42
				state["StartedAt"] = "boot-" + id
			}
			reply(map[string]any{"Id": id, "Name": "/" + c.name, "State": state, "Image": e.image, "Config": c.Config, "HostConfig": c.HostConfig, "Path": "sleep", "Args": []string{"infinity"},
				"NetworkSettings": map[string]any{"Networks": map[string]any{"medai-isolated": map[string]string{"NetworkID": "net"}}},
				"Mounts":          []map[string]any{{"Type": "bind", "Source": c.HostConfig.Mounts[0].Source, "Destination": "/data", "RW": true}}})
		case suffix("/start"):
			if len(c.HostConfig.DeviceRequests) > 0 {
				e.starts++
				if e.failStart {
					w.WriteHeader(500)
					fmt.Fprint(w, `{"message":"synthetic startup failure"}`)
					return
				}
			}
			c.status = "running"
			w.WriteHeader(204)
		case suffix("/stop"):
			c.status = "exited"
			w.WriteHeader(204)
		case r.Method == "DELETE":
			delete(e.containers, id)
			w.WriteHeader(204)
		case suffix("/changes"):
			fmt.Fprint(w, "[]")
		case suffix("/top"):
			fmt.Fprint(w, `{"Processes":[["42","1","docker-init"],["43","42","sleep"]]}`)
		case suffix("/stats"):
			fmt.Fprint(w, `{"cpu_stats":{"cpu_usage":{"total_usage":1}},"blkio_stats":{"io_service_bytes_recursive":[]}}`)
		case suffix("/exec"):
			var req client.ExecCreateOptions
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				e.t.Error(err)
				return
			}
			if req.AttachStdout {
				http.NotFound(w, r)
				return
			} // Git unavailable
			if len(req.Cmd) != 8 || req.Cmd[0] != "python3" {
				e.t.Error("unexpected exec")
				http.NotFound(w, r)
				return
			}
			if c.status != "running" || len(c.HostConfig.DeviceRequests) != 1 || req.User != c.User || req.WorkingDir != "/data" || req.Cmd[len(req.Cmd)-1] != "synthetic-receipt-only" {
				e.t.Error("invalid training exec")
			}
			e.execs++
			e.target, e.prefix = id, req.Cmd[5]
			fmt.Fprint(w, `{"Id":"receipt"}`)
		default:
			e.t.Errorf("unexpected %s %s", r.Method, path)
			http.NotFound(w, r)
		}
	}
}

func dispatchAvailability(t *testing.T, f contentionFixture, want int) {
	t.Helper()
	nodes, err := service.GPUInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range nodes {
		if node.ID != f.node {
			continue
		}
		if node.Reason != "" || node.Available != int64(want) {
			t.Fatalf("expected %d available: %+v", want, node)
		}
		return
	}
	t.Fatal("missing GPU node")
}

func failedDispatch(t *testing.T, f contentionFixture, e *dispatchEngine, m contender, run model.TrainingRun, starts int) {
	t.Helper()
	settleDispatch(t, f)
	q := f.request(t, m, "failed")
	got := dispatchHistory(t, f, m)
	if q.ID != run.Queue.ID || q.FinishedAt == nil || got.Run != run.Run || got.Status != "interrupted" || got.StartedAt != nil || got.FinishedAt == nil || !strings.Contains(got.Result, "自动开机失败") {
		t.Fatal(q, got)
	}
	var inbox struct{ Rows []model.Notice }
	expectFileResponse(t, f.call("GET", "/instance/notices", m.token, "", nil, nil), 0, &inbox)
	training := slices.DeleteFunc(inbox.Rows, func(n model.Notice) bool { return n.Kind != "training" })
	if len(training) != 1 || !strings.Contains(training[0].Message, fmt.Sprintf("训练 #%d ", run.ID)) {
		t.Fatal(inbox)
	}
	dispatchAvailability(t, f, 1)
	f.free(t, run.Cards)
	settleDispatch(t, f)
	dispatchAvailability(t, f, run.Cards)
	checkDispatchUsage(t, f, m, 0)
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.devices) != run.Cards || e.starts != starts || e.execs != 0 || e.launches != 0 {
		t.Fatalf("devices=%v starts=%d execs=%d launches=%d", e.devices, e.starts, e.execs, e.launches)
	}
}

// Observe the real allocation start, then replay a synthetic return at +30 min.
// The keep action leaves the container allocated after the supervisor exits.
func checkDispatchUsage(t *testing.T, f contentionFixture, m contender, cards int) {
	t.Helper()
	now := time.Now().UTC()
	report := func() service.GPUReport {
		t.Helper()
		r, err := service.GPUUsageReport(f.db, service.UsageFilter{Viewer: m.owner, Owner: m.owner, Node: f.node, From: now.Add(-time.Hour), To: now.Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	var start time.Time
	var ids []string
	for _, row := range report().Rows {
		if row.Kind != "分配" {
			continue
		}
		if start.IsZero() {
			start = row.Start
		}
		if row.InstanceID != m.id || row.Status != "在用" || !row.Start.Equal(start) {
			t.Fatal(row)
		}
		ids = append(ids, row.Device)
	}
	if len(ids) != cards {
		t.Fatal(ids)
	}
	slices.Sort(ids)
	for i, id := range ids {
		if id != f.proof.Cards[i].UUID {
			t.Fatal(ids)
		}
	}
	if cards > 0 {
		var inst model.Instance
		inst.ID = m.id
		for range 2 {
			if err := service.SyncGPUAllocation(f.db, inst, start.Add(30*time.Minute), "released"); err != nil {
				t.Fatal(err)
			}
		}
	}
	r := report()
	if r.CardHours != float64(cards)/2 {
		t.Fatal(r)
	}
	for _, row := range r.Rows {
		if row.Kind == "分配" && (row.Status != "已释放" || row.CardHours != 0.5) {
			t.Fatal(row)
		}
	}
}

func approveDispatch(t *testing.T, f contentionFixture, m contender) model.TrainingRun {
	t.Helper()
	run := submitDispatch(t, f, m, 2)
	f.tick(t)
	f.request(t, m, "authorization")
	now := time.Now().UTC()
	id, err := service.UpdateGPUGrant(t.Context(), m.owner, false, service.GrantRequest{Action: "submit", InstanceID: m.id, GPU: 2, CPU: 24, MemoryGiB: 48, Purpose: "合成实验", StartsAt: now.Add(-time.Minute), EndsAt: now.Add(13 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.UpdateGPUGrant(t.Context(), 1, true, service.GrantRequest{Action: "approve", ID: id, Reason: "合成验收"}); err != nil {
		t.Fatal(err)
	}
	f.tick(t)
	f.tick(t)
	f.request(t, m, "queued")
	f.free(t, 1)
	f.tick(t)
	if q := f.request(t, m, "queued"); q.ID != run.Queue.ID || q.HeldAt != nil {
		t.Fatal(q)
	}
	// The queue protects the next card from newcomers. This priority is
	// distinct from an allocation or a hold charged to the waiting member.
	checkDispatchUsage(t, f, m, 0)
	return run
}

func raceDispatch(t *testing.T) {
	f, e := dispatchFixture(t, 2)
	f.free(t, 1)
	const path = "/instance/switchSpec"
	type response struct {
		m   contender
		rec *httptest.ResponseRecorder
	}
	gate := make(chan struct{})
	results := make(chan response, 2)
	for _, m := range f.members {
		go func() {
			<-gate
			results <- response{m, f.json("POST", path, m.token, service.SwitchRequest{Action: "preview", InstanceID: m.id, GPUs: ptr(int64(1))})}
		}()
	}
	close(gate)
	a, b := <-results, <-results
	var envelope struct{ Code int }
	if err := json.Unmarshal(a.rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Code != 0 {
		a, b = b, a
	}
	var preview service.SwitchPreview
	expectFileResponse(t, a.rec, 0, &preview)
	expectFileResponse(t, b.rec, 7, nil)
	confirm := service.SwitchRequest{Action: "confirm", InstanceID: a.m.id, Token: preview.Token, GPUs: ptr(int64(1))}
	expectFileResponse(t, f.json("POST", path, a.m.token, confirm), 0, nil)
	expectFileResponse(t, f.json("POST", path, a.m.token, confirm), 7, nil)
	expectFileResponse(t, f.json("POST", path, b.m.token, service.SwitchRequest{Action: "preview", InstanceID: b.m.id, GPUs: ptr(int64(1))}), 7, nil)
	dispatchAvailability(t, f, 0)
	checkDispatchUsage(t, f, b.m, 0)
	checkDispatchUsage(t, f, a.m, 1)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.starts != 1 || !slices.Equal(e.devices, []string{f.proof.Cards[0].UUID}) || e.execs != 0 {
		t.Fatal(e.starts, e.devices, e.execs)
	}
}
