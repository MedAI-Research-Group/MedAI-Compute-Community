package integration

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/google/uuid"
)

func TestTrainingRecovery(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, token := login(1)
	_, other := login(2)
	var phase atomic.Int32
	const card = "GPU-aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.45")
		case strings.HasSuffix(r.URL.Path, "/exec/private-exec/json"):
			if phase.CompareAndSwap(4, 5) {
				// The container restarted while its old exit reply was in flight.
				fmt.Fprint(w, `{"ID":"private-exec","ContainerID":"train","Running":false,"ExitCode":42}`)
				return
			}
			if phase.Load() == 6 {
				fmt.Fprint(w, `{"ID":"private-exec","ContainerID":"train","Running":false,"ExitCode":null}`)
				return
			}
			if phase.Load() == 0 {
				http.NotFound(w, r)
				return
			}
			fmt.Fprintf(w, `{"ID":"private-exec","ContainerID":"train","Running":%t,"ExitCode":42}`, phase.Load() == 1)
		case strings.HasSuffix(r.URL.Path, "/containers/train/json"):
			if phase.Load() == 5 {
				fmt.Fprint(w, `{"Id":"train","State":{"Running":true,"Status":"running","Pid":43,"StartedAt":"new-boot"}}`)
				return
			}
			device := card
			if phase.Load() == 3 {
				device = "GPU-bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
			}
			fmt.Fprintf(w, `{"Id":"train","State":{"Running":true,"Status":"running","Pid":42,"StartedAt":"boot"},"HostConfig":{"DeviceRequests":[{"Driver":"nvidia","DeviceIDs":[%q]}]}}`, device)
		default:
			t.Error("unexpected operation", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer daemon.Close()
	node := computenode.ComputeNode{UseTls: ptr(false), DockerAddress: ptr(strings.Replace(daemon.URL, "http://", "tcp://", 1))}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.db.Create(&node).Error)
	inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(node.ID)), ContainerId: ptr("train"), ContainerStatus: ptr("running"), WorkDirectoryID: ptr(uint(123))}
	inst.GPUDeviceIDs = []string{card}
	must(f.db.Create(&inst).Error)
	now := time.Now()
	var account system.SysUser
	must(f.db.First(&account, owner).Error)
	run := model.TrainingRun{Run: uuid.NewString(), OwnerID: owner, OwnerUUID: account.UUID.String(), SessionVersion: account.SessionVersion, InstanceID: inst.ID, NodeID: node.ID, DirectoryID: 123, Container: "train", Boot: "boot", ExecID: "private-exec", StartedAt: &now, Status: "running", Action: "keep"}
	must(f.db.Create(&run).Error)
	url := fmt.Sprintf("/instance/training?ID=%d", inst.ID)
	expectFileResponse(t, f.call("GET", url, other, "", nil, nil), 7, nil)
	expectFileResponse(t, f.call("GET", url+"&run="+run.Run, other, "", nil, nil), 7, nil)
	post := func(user, op, action string, code int) {
		expectFileResponse(t, f.json("POST", "/instance/training", user, map[string]any{"ID": inst.ID, "op": op, "run": run.Run, "action": action}), code, nil)
	}
	post(other, "plan", "stop", 7)
	post(token, "success", "stop", 7)
	post(token, "plan", "stop", 0)
	post(token, "plan", "keep", 0)
	post(token, "plan", "cpu", 0)
	read := func(want string) {
		var rows []model.TrainingRun
		resp := f.call("GET", url, token, "", nil, nil)
		expectFileResponse(t, resp, 0, &rows)
		if len(rows) != 1 || rows[0].Status != want || rows[0].Action != "keep" || strings.Contains(resp.Body.String(), "private-exec") {
			t.Fatal(resp.Body.String())
		}
	}
	tick := func() { must(service.ReconcileTraining(context.Background())) }
	tick()
	read("unknown")
	phase.Store(1)
	tick()
	read("running")
	phase.Store(2)
	tick()
	tick()
	read("success")
	post(token, "plan", "stop", 7)
	for user, want := range map[string]int{token: 1, other: 0} {
		var inbox struct{ Rows []model.Notice }
		expectFileResponse(t, f.call("GET", "/instance/notices", user, "", nil, nil), 0, &inbox)
		count := 0
		for _, notice := range inbox.Rows {
			if notice.Kind == "training" {
				count++
				if strings.Contains(notice.Message, "private-exec") || !strings.Contains(notice.Message, "成功") {
					t.Fatal("unsafe or incorrect notice")
				}
			}
		}
		if count != want {
			t.Fatalf("wanted %d training notices, got %d", want, count)
		}
	}
	stale := run
	stale.ID, stale.Run, stale.Boot, stale.Action = 0, uuid.NewString(), "previous-boot", "stop"
	must(f.db.Create(&stale).Error)
	tick()
	var rows []model.TrainingRun
	expectFileResponse(t, f.call("GET", url, token, "", nil, nil), 0, &rows)
	if len(rows) != 2 || rows[0].Status != "interrupted" || rows[1].Status != "success" {
		t.Fatalf("stale generation affected current run: %+v", rows)
	}
	// Restore a committed submission after a crash before Docker exec creation.
	// The daemon rejects any attempt to create or start another process.
	pending := run
	pending.ID, pending.Run, pending.Status = 0, uuid.NewString(), "starting"
	pending.ExecID, pending.StartedAt = "", nil
	pending.Submission = ptr(strings.Repeat("a", 64))
	pending.Experiment, pending.Project, pending.Cards = "合成样本", "/data/demo", 1
	must(f.db.Create(&pending).Error)
	tick()
	tick()
	expectFileResponse(t, f.call("GET", url, token, "", nil, nil), 0, &rows)
	if len(rows) != 3 || rows[0].Run != pending.Run || rows[0].Status != "interrupted" || rows[0].StartedAt != nil || !strings.Contains(rows[0].Result, "未重试") {
		t.Fatalf("unstarted submission was replayed or lost: %+v", rows)
	}

	// Crash after committing the exec ID, before receiving the start response.
	lost := pending
	lost.ID, lost.Run, lost.Submission = 0, uuid.NewString(), ptr(strings.Repeat("b", 64))
	lost.ExecID, lost.Status, lost.Action = "private-exec", "unknown", "stop"
	lost.LaunchAttempt, lost.LaunchDevices = &now, []string{card}
	must(f.db.Create(&lost).Error)
	phase.Store(3)
	tick()
	tick()
	expectFileResponse(t, f.call("GET", url, token, "", nil, nil), 0, &rows)
	if rows[0].Status != "unknown" || rows[0].FinishedAt != nil || rows[0].StartedAt != nil || rows[0].Action != "keep" || !strings.Contains(rows[0].Result, "设备") {
		t.Fatalf("accepted exit on a different device: %+v", rows[0])
	}
	phase.Store(1)
	tick()
	tick()
	expectFileResponse(t, f.call("GET", url, token, "", nil, nil), 0, &rows)
	if rows[0].Status != "running" || rows[0].Action != "keep" || rows[0].StartedAt == nil || !rows[0].StartedAt.Equal(now) {
		t.Fatalf("lost start receipt was not reconciled: %+v", rows[0])
	}
	var events struct{ List []system.ComputeEvent }
	auditURL := fmt.Sprintf("/hostSystem/audit?instanceId=%d&action=training.reconcile", inst.ID)
	expectFileResponse(t, f.call("GET", auditURL, f.admin, "", nil, nil), 0, &events)
	if len(events.List) != 4 || events.List[0].Target != fmt.Sprintf("training/%d", lost.ID) || events.List[0].Reason != "running" || events.List[1].Reason != "devices" {
		t.Fatalf("missing or repeated recovery audit: %+v", events)
	}
	phase.Store(6)
	tick()
	expectFileResponse(t, f.call("GET", url, token, "", nil, nil), 0, &rows)
	if rows[0].Status != "unknown" || rows[0].FinishedAt != nil {
		t.Fatalf("missing exit code treated as final: %+v", rows[0])
	}
	phase.Store(4)
	tick()
	phase.Store(2)
	tick()
	expectFileResponse(t, f.call("GET", url, token, "", nil, nil), 0, &rows)
	if rows[0].Status != "interrupted" || !strings.Contains(rows[0].Result, "批次") {
		t.Fatalf("late exit from another generation accepted: %+v", rows[0])
	}
}

func TestTrainingSubmissionPreflight(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, token := login(1)
	_, other := login(2)
	inst := model.Instance{UserId: ptr(int64(owner)), ContainerStatus: ptr("exited")}
	if err := f.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	url := fmt.Sprintf("/instance/training?ID=%d", inst.ID)
	var preview struct{ Blocked string }
	expectFileResponse(t, f.call("GET", url+"&preview=1", token, "", nil, nil), 0, &preview)
	if !strings.Contains(preview.Blocked, "启动") {
		t.Fatalf("missing reason: %v", preview)
	}
	expectFileResponse(t, f.call("GET", url+"&preview=1", other, "", nil, nil), 7, nil)
	body := map[string]any{"ID": inst.ID, "op": "submit", "experiment": "demo", "project": "/data", "command": "echo private", "action": "cpu", "notification": "local", "cards": 1, "minutes": 60, "boot": "old", "key": strings.Repeat("a", 32)}
	for _, user := range []string{other, token} {
		expectFileResponse(t, f.json("POST", "/instance/training", user, body), 7, nil)
	}
	for _, project := range []string{"/data/../etc", "/data-other", "relative", "/data/link/../../root"} {
		body["project"] = project
		resp := f.json("POST", "/instance/training", token, body)
		expectFileResponse(t, resp, 7, nil)
		if !strings.Contains(resp.Body.String(), "项目目录") || strings.Contains(resp.Body.String(), "echo private") {
			t.Fatal("missing path rejection or leaked command")
		}
	}
	var rows []model.TrainingRun
	expectFileResponse(t, f.call("GET", url, token, "", nil, nil), 0, &rows)
	if len(rows) != 0 {
		t.Fatal("blocked submission created a run")
	}
}
