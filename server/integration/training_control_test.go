package integration

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func TestTrainingCancellationReceipt(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, token := login(1)
	_, other := login(2)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var exited, holdReceipt atomic.Bool
	inspecting, release := make(chan struct{}), make(chan struct{})
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.45")
		case strings.HasSuffix(r.URL.Path, "/containers/demo/json"):
			fmt.Fprint(w, `{"Id":"demo","State":{"Running":true,"Status":"running","Pid":42,"StartedAt":"now"},"HostConfig":{"DeviceRequests":[{"Driver":"nvidia","DeviceIDs":["GPU-target"]}]}}`)
		case strings.HasSuffix(r.URL.Path, "/exec/target/json"):
			if holdReceipt.Swap(false) {
				close(inspecting)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			fmt.Fprintf(w, `{"ID":"target","ContainerID":"demo","Running":%t,"ExitCode":43}`, !exited.Load())
		default:
			t.Error("unexpected operation", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer daemon.Close()
	node := computenode.ComputeNode{UseTls: ptr(false), DockerAddress: ptr(strings.Replace(daemon.URL, "http://", "tcp://", 1))}
	must(f.db.Create(&node).Error)
	path := filepath.Join(filepath.Dir(f.dir), "medai-tianqi-cancel")
	must(os.Mkdir(path, 0700))
	dir := model.WorkDirectory{Name: filepath.Base(path), Path: path, OwnerID: &owner, NodeID: node.ID}
	must(f.db.Create(&dir).Error)
	inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(node.ID)), ContainerId: ptr("demo"), ContainerStatus: ptr("running"), WorkDirectoryID: &dir.ID}
	inst.GPUDeviceIDs = []string{"GPU-target"}
	must(f.db.Create(&inst).Error)
	start := time.Now().UTC().Truncate(time.Second).Add(-30 * time.Minute)
	must(f.db.Create(&model.GPUAllocation{OwnerID: owner, InstanceID: inst.ID, NodeID: node.ID, Device: "GPU-target", StartedAt: start}).Error)
	var user system.SysUser
	must(f.db.First(&user, owner).Error)
	run := model.TrainingRun{OwnerID: owner, OwnerUUID: user.UUID.String(), SessionVersion: user.SessionVersion, InstanceID: inst.ID, DirectoryID: dir.ID, NodeID: node.ID, Run: uuid.NewString(), Boot: "old", Container: "demo", ExecID: "target", Status: "running", Action: "cpu"}
	must(f.db.Create(&run).Error)
	cancel := func(auth string, confirmed bool, code int) {
		t.Helper()
		expectFileResponse(t, f.json("POST", "/instance/training", auth, map[string]any{"ID": inst.ID, "op": "cancel", "run": run.Run, "confirmed": confirmed}), code, nil)
	}
	cancel(token, true, 7)
	run.ID, run.Run, run.Boot = 0, uuid.NewString(), "now"
	run.Cards, run.LaunchDevices, run.LaunchAttempt = 1, inst.GPUDeviceIDs, &start
	run.Status, run.Submission = "unknown", ptr(strings.Repeat("d", 64))
	run.Notification = "local"
	must(f.db.Create(&run).Error)
	read := func() model.TrainingRun {
		var rows []model.TrainingRun
		expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/training?ID=%d", inst.ID), token, "", nil, nil), 0, &rows)
		if len(rows) != 2 || rows[0].Run != run.Run || rows[1].CancelRequested {
			t.Fatal(rows)
		}
		return rows[0]
	}
	// A late queue withdrawal races the first positive start receipt.
	// It must never become permission to signal the now-running exec.
	holdReceipt.Store(true)
	done := make(chan error, 1)
	go func() { done <- service.ReconcileTraining(t.Context()) }()
	select {
	case err := <-done:
		t.Fatalf("missing launch inspection: %v", err)
	case <-inspecting:
		close(release)
	}
	withdrawal := service.ChangeTraining(t.Context(), owner, service.TrainingChange{ID: inst.ID, Op: "cancel", Run: run.Run})
	must(<-done)
	if withdrawal == nil {
		t.Fatal("unconfirmed withdrawal accepted during start")
	}
	if r := read(); r.Status != "running" || r.StartedAt == nil || r.CancelRequested || r.FinishedAt != nil {
		t.Fatal(r)
	}
	cancel(other, true, 7)
	cancel(token, false, 7)
	cancel(token, true, 0)
	cancel(token, true, 0)
	must(service.ReconcileTraining(t.Context()))
	if r := read(); r.Status != "unknown" || !r.CancelRequested || r.FinishedAt != nil || r.Action != "keep" {
		t.Fatal(r)
	}
	// Advance the reporting cutoff while the same exec remains live.
	// A release at cancellation would cap both reports at about half an hour.
	for _, elapsed := range []time.Duration{30 * time.Minute, time.Hour} {
		must(service.ReconcileTraining(t.Context()))
		report, err := service.GPUUsageReport(f.db, service.UsageFilter{
			Viewer: owner, Device: "GPU-target", From: start, To: start.Add(elapsed),
		})
		must(err)
		if report.CardHours != elapsed.Hours() || len(report.Rows) != 1 || report.Rows[0].InstanceID != inst.ID || report.Rows[0].Status != "在用" {
			t.Fatal(report)
		}
	}
	exited.Store(true)
	must(service.ReconcileTraining(t.Context()))
	if r := read(); r.Status != "cancelled" || r.FinishedAt == nil || !strings.Contains(r.Result, "取消") {
		t.Fatal(r)
	}
	cancel(token, true, 7)
}

func TestTrainingRetryPreflight(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, token := login(1)
	_, other := login(2)
	var account system.SysUser
	if err := f.db.First(&account, owner).Error; err != nil {
		t.Fatal(err)
	}
	inst := model.Instance{UserId: ptr(int64(owner)), ContainerStatus: ptr("exited"), WorkDirectoryID: ptr(uint(123))}
	if err := f.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	original := model.TrainingRun{OwnerID: owner, OwnerUUID: account.UUID.String(), InstanceID: inst.ID, DirectoryID: 123, Submission: ptr(strings.Repeat("b", 64)), Run: uuid.NewString(), Status: "cancelled", Result: "成员确认取消", FinishedAt: ptr(time.Now()), Experiment: "demo", Project: "/data", Minutes: 60, Cards: 1, Notification: "local", Action: "keep", SubmittedAction: "cpu"}
	original.CommandDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(original.Run+"\x00echo demo")))
	if err := f.db.Create(&original).Error; err != nil {
		t.Fatal(err)
	}
	request := service.TrainingChange{ID: inst.ID, Op: "submit", RetryOf: original.ID, Key: strings.Repeat("a", 32), Command: "echo demo", Project: "/data", Boot: "fresh", Cards: 1, Minutes: 60, Experiment: "demo", Notification: "local", Action: "cpu"}
	reject := func(auth, want string) {
		t.Helper()
		resp := f.json("POST", "/instance/training", auth, request)
		expectFileResponse(t, resp, 7, nil)
		if !strings.Contains(resp.Body.String(), want) || strings.Contains(resp.Body.String(), "echo demo") {
			t.Fatal(resp.Body.String())
		}
	}
	reject(other, "无法核实")
	request.Command = "changed"
	reject(token, "原配置")
	request.Command = "echo demo"
	request.Minutes = 61
	reject(token, "原配置")
	request.Minutes = 60
	reject(token, "启动")
	var rows []model.TrainingRun
	resp := f.call("GET", fmt.Sprintf("/instance/training?ID=%d", inst.ID), token, "", nil, nil)
	expectFileResponse(t, resp, 0, &rows)
	if len(rows) != 1 || rows[0].Run != original.Run || rows[0].Result != original.Result || strings.Contains(resp.Body.String(), original.CommandDigest) {
		t.Fatal(resp.Body.String())
	}

	// Restore the independent receipt as after a lost response. Repeated
	// requests must find that same run even though the instance is now off.
	payload, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	receipt := original
	receipt.ID, receipt.Run, receipt.RetryOf = 0, uuid.NewString(), original.ID
	receipt.Status, receipt.Result = "failed", "启动失败"
	receipt.Submission = ptr(fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%s", owner, request.Key)))))
	receipt.RequestHash = fmt.Sprintf("%x", sha256.Sum256(payload))
	if err := f.db.Create(&receipt).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		var got model.TrainingRun
		resp := f.json("POST", "/instance/training", token, request)
		expectFileResponse(t, resp, 0, &got)
		if got.Run != receipt.Run || got.RetryOf != original.ID || got.Result != "启动失败" || strings.Contains(resp.Body.String(), "echo demo") {
			t.Fatal(resp.Body.String())
		}
	}
	request.RetryOf = 0
	reject(token, "无法核实")
}

func TestHeldTrainingWithdrawal(t *testing.T) {
	f := newFileFixture(t)
	owner, token := f.memberLogin(t)(1)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var user system.SysUser
	must(f.db.First(&user, owner).Error)
	inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(22)), ContainerStatus: ptr("running"), ContainerId: ptr("cpu")}
	must(f.db.Create(&inst).Error)
	run := model.TrainingRun{OwnerID: owner, OwnerUUID: user.UUID.String(), SessionVersion: user.SessionVersion, InstanceID: inst.ID, NodeID: 22, Run: uuid.NewString(), Status: "queued", Action: "cpu", Submission: ptr(strings.Repeat("e", 64)), DeferredCommand: []byte("opaque")}
	must(f.db.Create(&run).Error)
	q := model.GPURequest{TrainingRunID: run.ID, OwnerID: owner, OwnerUUID: user.UUID.String(), SessionVersion: user.SessionVersion, InstanceID: inst.ID, NodeID: 22, Version: 2, GPUs: 1, Status: "held", Deadline: ptr(time.Now().Add(time.Minute)), AutoStart: true, AllowSwitch: true}
	must(f.db.Create(&q).Error)
	for _, code := range []int{0, 7} {
		expectFileResponse(t, f.json("POST", "/instance/training", token, map[string]any{"ID": inst.ID, "op": "cancel", "run": run.Run}), code, nil)
	}
	must(service.ProcessQueue(t.Context()))
	var report struct{ Requests []model.GPURequest }
	expectFileResponse(t, f.call("GET", "/instance/gpuQueue", token, "", nil, nil), 0, &report)
	if len(report.Requests) != 1 || report.Requests[0].Status != "cancelled" || report.Requests[0].FinishedAt == nil {
		t.Fatal(report)
	}
	var rows []model.TrainingRun
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/training?ID=%d", inst.ID), token, "", nil, nil), 0, &rows)
	if len(rows) != 1 || rows[0].Status != "cancelled" || rows[0].StartedAt != nil || !strings.Contains(rows[0].Result, "撤回") {
		t.Fatal(rows)
	}
}
