package integration

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

type recallMachine struct {
	sync.Mutex
	devices                      []string
	boot                         string
	stopped                      bool
	failStop, offline, wrongExit bool
}

type recallFixture struct {
	contentionFixture
	machine *recallMachine
}

func newRecallFixture(t *testing.T) recallFixture {
	f := recallFixture{contentionFixture: newContentionFixture(t, 3)}
	f.free(t, 8)
	for i, c := range f.proof.Cards {
		var owner uint
		if i >= 4 {
			owner = f.members[0].owner
		}
		if err := f.db.Create(&model.GPUOwnership{NodeID: f.node, UUID: c.UUID, OwnerID: owner, Version: 1}).Error; err != nil {
			t.Fatal(err)
		}
	}
	m := &recallMachine{devices: []string{f.proof.Cards[3].UUID, f.proof.Cards[4].UUID}, boot: "one"}
	f.machine = m
	var inst model.Instance
	if err := f.db.First(&inst, f.members[1].id).Error; err != nil {
		t.Fatal(err)
	}
	dir := model.WorkDirectory{Name: "training", OwnerID: &f.members[1].owner, NodeID: f.node, Path: t.TempDir()}
	dir.ID = 101
	if err := f.db.Create(&dir).Error; err != nil {
		t.Fatal(err)
	}
	inst.ContainerStatus = ptr("running")
	inst.GPUDeviceIDs = m.devices
	inst.ProvisionedSpec.GpuCount = 2
	if err := f.db.Save(&inst).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.SyncGPUAllocation(f.db, inst, time.Now(), "running"); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(t.TempDir(), "recall.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.Lock()
		defer m.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.45")
		case strings.HasSuffix(r.URL.Path, "/info"):
			fmt.Fprint(w, `{"ID":"test-engine","DefaultRuntime":"runc","Runtimes":{"nvidia":{}}}`)
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			fmt.Fprint(w, "[]")
		case strings.HasSuffix(r.URL.Path, "/fixture1/json"):
			if m.offline {
				http.Error(w, "offline", 503)
				return
			}
			id := "fixture1"
			if m.stopped && m.wrongExit {
				id = "unrelated"
			}
			status := "running"
			if m.stopped {
				status = "exited"
			}
			devices, _ := json.Marshal(m.devices)
			fmt.Fprintf(w, `{"Id":%q,"State":{"Running":%t,"Status":%q,"Pid":42,"StartedAt":%q},"HostConfig":{"RestartPolicy":{"Name":"no"},"DeviceRequests":[{"Driver":"nvidia","DeviceIDs":%s}]}}`, id, !m.stopped, status, m.boot, devices)
		case strings.HasSuffix(r.URL.Path, "/fixture1/stop"):
			if m.failStop {
				m.offline = true
				http.Error(w, "timeout", 504)
				return
			}
			m.stopped = true
			w.WriteHeader(204)
		default:
			http.NotFound(w, r)
		}
	})}
	go server.Serve(ln)
	t.Cleanup(func() { server.Close() })
	t.Setenv("MEDAI_ENGINE_SOCKET", socket)
	return f
}

type recallReply struct {
	Token     string
	Instances []struct {
		InstanceID           uint
		BorrowerName, Result string
		Devices, Selected    []string
	}
}

func (f recallFixture) recall(t *testing.T, user, code int, action, token string, indices ...int) recallReply {
	t.Helper()
	ids := []string{}
	for _, i := range indices {
		ids = append(ids, f.proof.Cards[i].UUID)
	}
	var out recallReply
	rec := f.json("POST", "/instance/gpuRecall", f.members[user].token, map[string]any{"action": action, "nodeId": f.node, "devices": ids, "token": token})
	expectFileResponse(t, rec, code, &out)
	return out
}

func TestGPURecallPreview(t *testing.T) {
	f := newRecallFixture(t)
	f.recall(t, 2, 7, "preview", "", 4)
	f.recall(t, 0, 7, "preview", "", 3)
	p := f.recall(t, 0, 0, "preview", "", 4)
	if p.Token == "" || len(p.Instances) != 1 {
		t.Fatal(p)
	}
	i := p.Instances[0]
	if i.InstanceID != f.members[1].id || i.BorrowerName == "" || !slices.Equal(i.Devices, f.machine.devices) || !slices.Equal(i.Selected, f.machine.devices[1:]) || f.machine.stopped {
		t.Fatal(p)
	}
}

func TestGPURecallConfirm(t *testing.T) {
	f := newRecallFixture(t)
	p := f.recall(t, 0, 0, "preview", "", 4)
	f.recall(t, 2, 7, "confirm", p.Token, 4)
	f.recall(t, 0, 7, "confirm", p.Token, 3)
	f.machine.Lock()
	f.machine.boot = "two"
	f.machine.Unlock()
	f.recall(t, 0, 7, "confirm", p.Token, 4)
	p = f.recall(t, 0, 0, "preview", "", 4)
	f.machine.Lock()
	f.machine.devices[0] = f.proof.Cards[2].UUID
	f.machine.Unlock()
	f.recall(t, 0, 7, "confirm", p.Token, 4)
	f.machine.Lock()
	f.machine.devices[0] = f.proof.Cards[3].UUID
	f.machine.Unlock()
	p = f.recall(t, 0, 0, "preview", "", 4)
	result := f.recall(t, 0, 0, "confirm", p.Token, 4)
	if len(result.Instances) != 1 || !strings.Contains(result.Instances[0].Result, "预留") {
		t.Fatal(result)
	}
	f.recall(t, 0, 7, "confirm", p.Token, 4)
	f.checkStopped(t)
}

func (f recallFixture) checkStopped(t *testing.T) {
	t.Helper()
	m := f.members[1]
	var inst model.Instance
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/findInstance?ID=%d", m.id), m.token, "", nil, nil), 0, &inst)
	if inst.ContainerStatus == nil || *inst.ContainerStatus != "exited" || inst.ContainerId == nil || *inst.ContainerId != "fixture1" {
		t.Fatalf("unexpected instance %+v", inst)
	}
	dirs := f.workDirectories(t, m.token).Directories
	if len(dirs) != 1 || dirs[0].ID != 101 || len(dirs[0].Instances) != 1 || dirs[0].Instances[0].ID != m.id {
		t.Fatal(dirs)
	}
	var inbox service.NoticeInbox
	expectFileResponse(t, f.call("GET", "/instance/notices", m.token, "", nil, nil), 0, &inbox)
	if len(inbox.Rows) != 1 || !strings.Contains(inbox.Rows[0].Message, "收回") || !strings.Contains(inbox.Rows[0].Message, "重新申请") {
		t.Fatal(inbox)
	}
}

func (f recallFixture) state(t *testing.T, index int, want string) *time.Time {
	t.Helper()
	var mine struct {
		Cards []struct {
			UUID, State string
			ExpiresAt   *time.Time
		}
	}
	expectFileResponse(t, f.call("GET", sharingPath, f.members[0].token, "", nil, nil), 0, &mine)
	for _, c := range mine.Cards {
		if c.UUID == f.proof.Cards[index].UUID && c.State == want {
			return c.ExpiresAt
		}
	}
	t.Fatalf("expected %s on %d, got %+v", want, index, mine)
	return nil
}

func TestGPURecallRelease(t *testing.T) {
	f := newRecallFixture(t)
	p := f.recall(t, 0, 0, "preview", "", 4)
	now := time.Now()
	f.recall(t, 0, 0, "confirm", p.Token, 4)
	until := f.state(t, 4, "held")
	if until == nil || until.Before(now.Add(14*time.Minute+59*time.Second)) || until.After(time.Now().Add(15*time.Minute+time.Second)) {
		t.Fatal(until)
	}
	f.recall(t, 1, 7, "release", "", 4)
	f.recall(t, 0, 7, "release", "", 4, 5)
	f.state(t, 4, "held")
	f.recall(t, 0, 0, "release", "", 4)
	f.state(t, 4, "free")
	f.recall(t, 0, 7, "release", "", 4)
	var report struct{ Events []model.GPUSharingEvent }
	expectFileResponse(t, f.call("GET", sharingPath, f.admin, "", nil, nil), 0, &report)
	for _, action := range []string{"recall", "release"} {
		if !slices.ContainsFunc(report.Events, func(e model.GPUSharingEvent) bool {
			return e.Actor == f.members[0].owner && e.InstanceID == f.members[1].id && e.UUID == f.proof.Cards[4].UUID && e.Action == action && e.Result != ""
		}) {
			t.Fatal(report)
		}
	}
}

func TestGPURecallRecovery(t *testing.T) {
	f := newRecallFixture(t)
	f.machine.failStop = true
	p := f.recall(t, 0, 0, "preview", "", 4)
	got := f.recall(t, 0, 0, "confirm", p.Token, 4)
	if len(got.Instances) != 1 || !strings.Contains(got.Instances[0].Result, "待核实") {
		t.Fatal(got)
	}
	f.state(t, 4, "pending")
	f.recall(t, 0, 7, "release", "", 4)
	f.recall(t, 0, 7, "confirm", p.Token, 4)
	// A fresh timer pass must not replay the stop while the engine is unreachable.
	_ = service.ReconcileGPURecalls(t.Context())
	f.state(t, 4, "pending")
	f.machine.Lock()
	f.machine.offline = false
	f.machine.stopped = true
	f.machine.Unlock()
	for range 2 {
		if err := service.ReconcileGPURecalls(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	f.state(t, 4, "held")
	f.checkStopped(t)
}

func TestGPURecallExpiry(t *testing.T) {
	f := newRecallFixture(t)
	old := f.db.NowFunc
	defer func() { f.db.NowFunc = old }()
	at := time.Now().UTC().Add(-3 * time.Minute)
	f.db.NowFunc = func() time.Time { return at }
	p := f.recall(t, 0, 0, "preview", "", 4)
	at = at.Add(3 * time.Minute)
	f.recall(t, 0, 7, "confirm", p.Token, 4)
	p = f.recall(t, 0, 0, "preview", "", 4)
	f.recall(t, 0, 0, "confirm", p.Token, 4)
	until := f.state(t, 4, "held")
	if until == nil {
		t.Fatal("missing expiry")
	}
	at = until.Add(-time.Second)
	if err := service.ReconcileGPURecalls(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.state(t, 4, "held")
	at = *until
	for range 2 {
		if err := service.ReconcileGPURecalls(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	f.state(t, 4, "free")
	var report struct{ Events []model.GPUSharingEvent }
	expectFileResponse(t, f.call("GET", sharingPath, f.admin, "", nil, nil), 0, &report)
	count := 0
	for _, e := range report.Events {
		if e.Action == "expire" && e.UUID == f.proof.Cards[4].UUID {
			count++
		}
	}
	if count != 1 {
		t.Fatal(report)
	}
}

func TestGPURecallWrongReleaseIdentity(t *testing.T) {
	f := newRecallFixture(t)
	f.machine.wrongExit = true
	p := f.recall(t, 0, 0, "preview", "", 4)
	got := f.recall(t, 0, 0, "confirm", p.Token, 4)
	if !strings.Contains(got.Instances[0].Result, "待核实") {
		t.Fatal(got)
	}
	f.state(t, 4, "pending")
}
