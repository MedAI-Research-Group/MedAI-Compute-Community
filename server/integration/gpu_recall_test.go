package integration

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

type recallMachine struct {
	sync.Mutex
	devices                      []string
	boot                         string
	stopEntered, resumeStop      chan struct{}
	stopped                      bool
	failStop, offline, wrongExit bool
}

type recallFixture struct {
	contentionFixture
	machine *recallMachine
}

func newRecallFixture(t *testing.T) recallFixture { return setupRecall(t, false) }
func setupRecall(t *testing.T, batch bool) recallFixture {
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
	if batch {
		m.devices = []string{f.proof.Cards[4].UUID, f.proof.Cards[5].UUID}
	}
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
	if batch {
		var other model.Instance
		if err := f.db.First(&other, f.members[2].id).Error; err != nil {
			t.Fatal(err)
		}
		other.ContainerStatus = ptr("running")
		other.GPUDeviceIDs = []string{f.proof.Cards[6].UUID}
		other.ProvisionedSpec.GpuCount = 1
		if err := f.db.Save(&other).Error; err != nil {
			t.Fatal(err)
		}
		if err := service.SyncGPUAllocation(f.db, other, time.Now(), "running"); err != nil {
			t.Fatal(err)
		}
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
			if !m.stopped {
				fmt.Fprint(w, `[{"Id":"fixture1"}]`)
				return
			}
			fmt.Fprint(w, "[]")
		case batch && strings.HasSuffix(r.URL.Path, "/fixture2/json"):
			fmt.Fprintf(w, `{"Id":"fixture2","State":{"Running":true,"Status":"running","Pid":99,"StartedAt":"two"},"HostConfig":{"DeviceRequests":[{"Driver":"nvidia","DeviceIDs":[%q]}]}}`, f.proof.Cards[6].UUID)
		case strings.HasSuffix(r.URL.Path, "/fixture0/json"):
			fmt.Fprint(w, `{"Id":"fixture0","State":{"Status":"exited"},"HostConfig":{"RestartPolicy":{"Name":"no"}}}`)
		case !batch && strings.HasSuffix(r.URL.Path, "/fixture2/json"):
			fmt.Fprintf(w, `{"Id":"fixture2","Image":"sha256:%s","State":{"Status":"exited"},"HostConfig":{"RestartPolicy":{"Name":"no"}}}`, strings.Repeat("a", 64))
		case batch && strings.HasSuffix(r.URL.Path, "/fixture2/stop"):
			t.Error("unverified instance stopped")
			w.WriteHeader(500)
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
			if m.stopEntered != nil {
				close(m.stopEntered)
				m.stopEntered = nil
				<-m.resumeStop
			}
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

func TestGPUSharingCurrentUser(t *testing.T) {
	f := newRecallFixture(t)
	var view struct {
		Cards []struct {
			OwnerName, BorrowerName, State string
			InstanceID                     uint
		}
	}
	expectFileResponse(t, f.call("GET", sharingPath, f.admin, "", nil, nil), 0, &view)
	if len(view.Cards) != 8 {
		t.Fatal(view)
	}
	pub, loan := view.Cards[3], view.Cards[4]
	if pub.State != "public" || loan.State != "borrowed" || pub.InstanceID != f.members[1].id || loan.InstanceID != pub.InstanceID || pub.BorrowerName == "" || pub.BorrowerName != loan.BorrowerName || loan.OwnerName == "" || loan.OwnerName == loan.BorrowerName {
		t.Fatal(pub, loan)
	}
	expectFileResponse(t, f.call("GET", sharingPath, f.members[1].token, "", nil, nil), 0, &view)
	if len(view.Cards) != 0 {
		t.Fatal(view)
	}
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

func TestGPURecallDisabledContributor(t *testing.T) {
	f := newRecallFixture(t)
	p := f.recall(t, 0, 0, "preview", "", 4)
	if err := f.db.Model(&system.SysUser{}).Where("id=?", f.members[0].owner).Update("enable", 2).Error; err != nil {
		t.Fatal(err)
	}
	r := f.json("POST", "/instance/gpuRecall", f.members[0].token, map[string]any{"action": "confirm", "nodeId": f.node, "devices": []string{f.proof.Cards[4].UUID}, "token": p.Token})
	if r.Code == 200 {
		expectFileResponse(t, r, 7, nil)
	}
	if f.machine.stopped {
		t.Fatal("disabled contributor stopped borrower")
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
	if msg := expectFileResponse(t, f.json("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", f.members[1].id), f.members[1].token, nil), 7, nil); !strings.Contains(msg, "收回") {
		t.Fatal(msg)
	}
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

func TestGPURecallBatch(t *testing.T) {
	f := setupRecall(t, true)
	p := f.recall(t, 0, 0, "preview", "", 6, 5, 4)
	if len(p.Instances) != 2 {
		t.Fatal(p)
	}
	for _, i := range p.Instances {
		if i.InstanceID == f.members[1].id && (len(i.Devices) != 2 || len(i.Selected) != 2) {
			t.Fatal(i)
		}
	}
	// A new allocation of card 6 conflicts with the second instance.
	if err := f.db.Create(&model.GPUAllocation{OwnerID: f.members[1].owner, NodeID: f.node, Device: f.proof.Cards[6].UUID, InstanceID: f.members[1].id + 100, StartedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	got := f.recall(t, 0, 0, "confirm", p.Token, 4, 5, 6)
	if len(got.Instances) != 2 {
		t.Fatal(got)
	}
	for _, i := range got.Instances {
		if i.InstanceID == f.members[1].id && !strings.Contains(i.Result, "预留") || i.InstanceID == f.members[2].id && !strings.Contains(i.Result, "未关机") {
			t.Fatal(i)
		}
	}
	f.checkStopped(t)
	f.state(t, 4, "held")
	f.state(t, 5, "held")
	f.recall(t, 0, 0, "release", "", 4)
	f.state(t, 5, "held")
}

func TestGPURecallScope(t *testing.T) {
	f := newRecallFixture(t)
	m := f.members[1]
	owner := f.members[0]
	for _, route := range []string{"/instance/stopInstance", "/instance/restartInstance"} {
		expectFileResponse(t, f.call("POST", fmt.Sprintf("%s?ID=%d", route, m.id), owner.token, "", nil, nil), 7, nil)
	}
	expectFileResponse(t, f.json("POST", "/instance/gpuRecall", f.admin, map[string]any{"action": "preview", "nodeId": f.node, "devices": []string{f.proof.Cards[4].UUID}}), 7, nil)
	f.recall(t, 0, 7, "preview", "", 4, 4)
	f.recall(t, 0, 7, "preview", "", 4, 3)
	p := f.recall(t, 0, 0, "preview", "", 4)
	if err := f.db.Model(&model.GPUOwnership{}).Where("node_id = ? AND uuid = ?", f.node, f.proof.Cards[4].UUID).Update("version", 2).Error; err != nil {
		t.Fatal(err)
	}
	f.recall(t, 0, 7, "confirm", p.Token, 4)
	f.recall(t, 0, 0, "preview", "", 4)
}

func TestGPURecallConcurrentPowerAndClaim(t *testing.T) {
	f := newRecallFixture(t)
	a, b, c := f.members[0], f.members[1], f.members[2]
	if err := f.db.Save(&model.ComputeQuota{OwnerID: b.owner, ComputeAmounts: model.ComputeAmounts{GPU: 2, CPU: 24, MemoryGiB: 48, Running: 1, Instances: 1}}).Error; err != nil {
		t.Fatal(err)
	}
	f.free(t, 0)
	f.change(t, c, service.QueueInput{Action: "join", RequestID: "join", GPUs: 1, AllowBorrow: true}, 0)
	f.free(t, 1)
	f.tick(t)
	hold := f.request(t, c, "held")
	var power struct {
		BorrowToken  string
		BorrowedGPUs int
	}
	start := fmt.Sprintf("/instance/startContainer?ID=%d&allowBorrow=true", b.id)
	expectFileResponse(t, f.json("POST", start+"&preview=true", b.token, nil), 0, &power)
	if power.BorrowedGPUs != 1 {
		t.Fatal(power)
	}
	p := f.recall(t, 0, 0, "preview", "", 4)
	entered, resume := make(chan struct{}), make(chan struct{})
	f.machine.Lock()
	f.machine.stopEntered, f.machine.resumeStop = entered, resume
	f.machine.Unlock()
	results := make(chan string, 4)
	post := func(path, token string, body any, want int) {
		r := f.json("POST", path, token, body)
		var out struct{ Code int }
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &out) != nil || out.Code != want {
			results <- path + " " + r.Body.String()
			return
		}
		results <- ""
	}
	go post("/instance/gpuRecall", a.token, map[string]any{"action": "confirm", "nodeId": f.node, "devices": []string{f.proof.Cards[4].UUID}, "token": p.Token}, 0)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		close(resume)
		t.Fatal("recall did not reach stop")
	}
	// Lose the queue's original spare card while the engine is stopping.
	// After release only the selected contribution card is healthy.
	f.free(t, 0)
	path := os.Getenv("MEDAI_GPU_INVENTORY_FILE")
	sample, err := os.ReadFile(path)
	if err != nil {
		close(resume)
		t.Fatal(err)
	}
	card := f.proof.Cards[4].UUID + ", NVIDIA L20, "
	if err := os.WriteFile(path, []byte(strings.Replace(string(sample), card+"4096", card+"0", 1)), 0600); err != nil {
		close(resume)
		t.Fatal(err)
	}
	go post(fmt.Sprintf("/instance/stopContainer?ID=%d", b.id), b.token, nil, 0)
	go post(start+"&borrowToken="+power.BorrowToken, b.token, nil, 7)
	go post(contentionPath, c.token, service.QueueInput{Action: "claim", RequestID: "claim", ID: hold.ID, Version: hold.Version}, 7)
	close(resume)
	for range 4 {
		if failure := <-results; failure != "" {
			t.Error(failure)
		}
	}
	f.checkStopped(t)
	f.state(t, 4, "held")
	f.request(t, c, "held")
	// The owner can still allocate the only healthy device. Neither competing
	// path acquired it, and no second public or borrowed allocation is possible.
	for _, m := range []contender{b, a} {
		want := 7
		if m == a {
			want = 0
		}
		body := map[string]any{"action": "preview", "instanceId": m.id, "gpus": 1, "allowBorrow": true}
		var plan struct{ Token string }
		expectFileResponse(t, f.json("POST", "/instance/switchSpec", m.token, body), want, &plan)
		if want == 0 {
			body["action"], body["token"] = "cancel", plan.Token
			expectFileResponse(t, f.json("POST", "/instance/switchSpec", m.token, body), 0, nil)
		}
	}
}

func TestGPURecallConcurrentConfirm(t *testing.T) {
	f := newRecallFixture(t)
	p := f.recall(t, 0, 0, "preview", "", 4)
	results := make(chan int, 2)
	for range 2 {
		go func() {
			rec := f.json("POST", "/instance/gpuRecall", f.members[0].token, map[string]any{"action": "confirm", "nodeId": f.node, "devices": []string{f.proof.Cards[4].UUID}, "token": p.Token})
			var out struct{ Code int }
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
				results <- -1
				return
			}
			results <- out.Code
		}()
	}
	codes := []int{<-results, <-results}
	slices.Sort(codes)
	if !slices.Equal(codes, []int{0, 7}) {
		t.Fatal(codes)
	}
	f.checkStopped(t)
	f.state(t, 4, "held")
}
