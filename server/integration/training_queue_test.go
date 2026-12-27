package integration

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/google/uuid"
)

// Restore the two durable rows as after a restart. Only observe the public
// training and queue APIs, including when the original browser is gone.
func TestQueuedTrainingRecovery(t *testing.T) {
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
	var user system.SysUser
	must(f.db.First(&user, owner).Error)
	inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(22)), ContainerId: ptr("cpu"), ContainerStatus: ptr("running"), ProvisionedSpec: &model.ResourceSpec{CpuCores: 4, MemoryGb: 8}}
	must(f.db.Create(&inst).Error)
	run := model.TrainingRun{OwnerID: owner, OwnerUUID: user.UUID.String(), SessionVersion: user.SessionVersion, InstanceID: inst.ID, NodeID: 22, Run: uuid.NewString(), Status: "queued", Action: "keep", Submission: ptr(strings.Repeat("a", 64)), DeferredCommand: []byte("opaque")}
	request := service.TrainingChange{ID: inst.ID, Op: "submit", Key: strings.Repeat("a", 32), Command: "echo synthetic-private", Project: "/data", Boot: "preview", Cards: 1, Minutes: 60, Experiment: "fixture", Notification: "local", Action: "keep", AllowSwitch: true}
	payload, err := json.Marshal(request)
	must(err)
	run.Submission = ptr(fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%s", owner, request.Key)))))
	run.RequestHash = fmt.Sprintf("%x", sha256.Sum256(payload))
	must(f.db.Create(&run).Error)
	q := model.GPURequest{TrainingRunID: run.ID, OwnerID: owner, OwnerUUID: user.UUID.String(), SessionVersion: user.SessionVersion, InstanceID: inst.ID, NodeID: 22, Version: 1, GPUs: 1, AutoStart: true, AllowSwitch: true, OriginalCID: "cpu", Status: "queued", Reason: "等待预约释放"}
	must(f.db.Create(&q).Error)
	read := func(status string) {
		t.Helper()
		resp := f.call("GET", fmt.Sprintf("/instance/training?ID=%d", inst.ID), token, "", nil, nil)
		var rows []model.TrainingRun
		expectFileResponse(t, resp, 0, &rows)
		if len(rows) != 1 || rows[0].Status != status || strings.Contains(resp.Body.String(), "b3BhcXVl") {
			t.Fatal(resp.Body.String())
		}
		if status == "queued" && (rows[0].Queue == nil || rows[0].Queue.Position != 1 || rows[0].Queue.Reason != "等待预约释放") {
			t.Fatal(resp.Body.String())
		}
	}
	must(service.ReconcileTraining(t.Context()))
	read("queued")
	for range 2 {
		var receipt model.TrainingRun
		resp := f.json("POST", "/instance/training", token, request)
		expectFileResponse(t, resp, 0, &receipt)
		if receipt.Run != run.Run || receipt.Queue == nil || receipt.Queue.ID != q.ID || strings.Contains(resp.Body.String(), "synthetic-private") {
			t.Fatal(resp.Body.String())
		}
	}
	request.Command = "echo changed"
	expectFileResponse(t, f.json("POST", "/instance/training", token, request), 7, nil)
	expectFileResponse(t, f.json("POST", "/instance/gpuQueue", token, map[string]any{"action": "update", "id": q.ID, "version": q.Version, "requestId": "modify-training"}), 7, nil)
	body := map[string]any{"ID": inst.ID, "op": "cancel", "run": run.Run}
	expectFileResponse(t, f.json("POST", "/instance/training", other, body), 7, nil)
	read("queued")
	// A lost submit response is retried while another tab withdraws the
	// queued run. Either serialization must preserve the original receipt.
	request.Command = "echo synthetic-private"
	gate := make(chan struct{})
	cancelled, retried := make(chan *httptest.ResponseRecorder, 1), make(chan *httptest.ResponseRecorder, 1)
	go func() {
		<-gate
		cancelled <- f.json("POST", "/instance/training", token, body)
	}()
	go func() {
		<-gate
		retried <- f.json("POST", "/instance/training", token, request)
	}()
	close(gate)
	withdrawal, replay := <-cancelled, <-retried
	expectFileResponse(t, withdrawal, 0, nil)
	var receipt model.TrainingRun
	expectFileResponse(t, replay, 0, &receipt)
	if receipt.Run != run.Run || receipt.StartedAt != nil || (receipt.Status != "queued" && receipt.Status != "cancelled") {
		t.Fatal(receipt)
	}
	must(service.ProcessQueue(t.Context()))
	read("cancelled")
	var late model.TrainingRun
	expectFileResponse(t, f.json("POST", "/instance/training", token, request), 0, &late)
	if late.Run != run.Run || late.Status != "cancelled" || late.Queue != nil || late.StartedAt != nil {
		t.Fatal(late)
	}
	var report struct{ Requests []model.GPURequest }
	expectFileResponse(t, f.call("GET", "/instance/gpuQueue", token, "", nil, nil), 0, &report)
	if len(report.Requests) != 1 || report.Requests[0].FinishedAt == nil || report.Requests[0].Status != "cancelled" {
		t.Fatal(report)
	}
	// A held request whose command can no longer be opened must free the
	// reservation without switching the running CPU session.
	t.Setenv("MEDAI_TRAINING_KEY_FILE", "")
	run.ID, run.Run, run.Submission = 0, uuid.NewString(), ptr(strings.Repeat("b", 64))
	run.Container, run.Boot, run.Cards = "cpu", "original", 1
	q.OriginalRun = "original"
	must(f.db.Create(&run).Error)
	q.ID, q.TrainingRunID, q.Status, q.Deadline = 0, run.ID, "held", ptr(time.Now().Add(time.Minute))
	must(f.db.Create(&q).Error)
	must(service.ProcessQueue(t.Context()))
	must(service.ReconcileTraining(t.Context()))
	expectFileResponse(t, f.call("GET", "/instance/gpuQueue", token, "", nil, nil), 0, &report)
	if len(report.Requests) != 2 || report.Requests[0].Status != "failed" || report.Requests[0].FinishedAt == nil {
		t.Fatal(report)
	}
	var rows []model.TrainingRun
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/training?ID=%d", inst.ID), token, "", nil, nil), 0, &rows)
	if len(rows) != 2 || rows[0].Status != "interrupted" || rows[0].StartedAt != nil || !strings.Contains(rows[0].Result, "密钥") {
		t.Fatal(rows)
	}
	var inbox struct{ Rows []model.Notice }
	expectFileResponse(t, f.call("GET", "/instance/notices", token, "", nil, nil), 0, &inbox)
	var notices int
	for _, n := range inbox.Rows {
		if n.Kind == "training" && strings.Contains(n.Message, "密钥") {
			notices++
		}
	}
	if notices != 1 {
		t.Fatal(inbox)
	}
	for i, tc := range []struct {
		reason   string
		deadline time.Time
		version  uint64
	}{
		{"过期", time.Now().Add(-time.Minute), user.SessionVersion},
		{"授权", time.Now().Add(time.Minute), user.SessionVersion + 1},
	} {
		run.ID, run.Run, run.Submission = 0, uuid.NewString(), ptr(strings.Repeat(string(rune('c'+i)), 64))
		run.SessionVersion = tc.version
		must(f.db.Create(&run).Error)
		q.ID, q.TrainingRunID, q.Deadline, q.SessionVersion = 0, run.ID, &tc.deadline, tc.version
		must(f.db.Create(&q).Error)
		must(service.ProcessQueue(t.Context()))
		must(service.ProcessQueue(t.Context()))
		expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/training?ID=%d", inst.ID), token, "", nil, nil), 0, &rows)
		if rows[0].Run != run.Run || rows[0].Status != "cancelled" || !strings.Contains(rows[0].Result, tc.reason) {
			t.Fatal(rows)
		}
	}
	// Invalid future reservations must release the slot before the start time.
	run.ID, run.Run, run.Submission, run.SessionVersion = 0, uuid.NewString(), ptr(strings.Repeat("f", 64)), user.SessionVersion
	must(f.db.Create(&run).Error)
	booked := q
	booked.ID, booked.TrainingRunID, booked.SessionVersion = 0, run.ID, user.SessionVersion
	booked.Status, booked.Deadline, booked.StartsAt, booked.EndsAt = "booked", nil, ptr(time.Now().Add(time.Hour)), ptr(time.Now().Add(2*time.Hour))
	must(f.db.Create(&booked).Error)
	must(service.ProcessQueue(t.Context()))
	must(f.db.First(&booked, booked.ID).Error)
	if booked.Status != "failed" || booked.FinishedAt == nil || !strings.Contains(booked.Reason, "密钥") {
		t.Fatal(booked)
	}
	// An offline grant can support browsing, but cannot authorize a switch.
	offline := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer offline.Close()
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", offline.URL+"/verify")
	run.ID, run.Run, run.Submission, run.SessionVersion = 0, uuid.NewString(), ptr(strings.Repeat("e", 64)), user.SessionVersion
	must(f.db.Create(&run).Error)
	q.ID, q.TrainingRunID, q.Deadline, q.SessionVersion = 0, run.ID, ptr(time.Now().Add(time.Minute)), user.SessionVersion
	must(f.db.Create(&q).Error)
	must(service.ProcessQueue(t.Context()))
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/training?ID=%d", inst.ID), token, "", nil, nil), 0, &rows)
	if rows[0].Run != run.Run || rows[0].Status != "interrupted" || !strings.Contains(rows[0].Result, "授权") {
		t.Fatal(rows)
	}
}
