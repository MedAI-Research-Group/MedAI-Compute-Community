package integration

import (
	"fmt"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/google/uuid"
)

func TestShortTrainingRequiresSeparateConsent(t *testing.T) {
	end := time.Now().Add(time.Hour)
	_, err := service.SubmitTraining(t.Context(), 1, service.TrainingChange{
		ID: 7, Op: "submit", Boot: "cpu", Key: strings.Repeat("b", 32), Experiment: "fixture", Project: "/data", Command: "echo fixture",
		Cards: 2, Minutes: 60, Notification: "local", AllowSwitch: true, ShortJob: true, EndsAt: &end,
	})
	if err == nil || !strings.Contains(err.Error(), "到点关机") {
		t.Fatalf("expected explicit shutdown consent, got %v", err)
	}
}

func TestDualTrainingAwaitingApproval(t *testing.T) {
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
	inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(22)), ContainerId: ptr("cpu"), ContainerStatus: ptr("running"), ProvisionedSpec: &model.ResourceSpec{CpuCores: 4, MemoryGb: 8}}
	must(f.db.Create(&inst).Error)
	run := model.TrainingRun{OwnerID: owner, OwnerUUID: user.UUID.String(), SessionVersion: user.SessionVersion, InstanceID: inst.ID, NodeID: 22, Run: uuid.NewString(), Status: "queued", Cards: 2, Minutes: 720, Action: "cpu", Submission: ptr(strings.Repeat("a", 64)), DeferredCommand: []byte("opaque")}
	must(f.db.Create(&run).Error)
	q := model.GPURequest{TrainingRunID: run.ID, OwnerID: owner, OwnerUUID: user.UUID.String(), SessionVersion: user.SessionVersion, InstanceID: inst.ID, NodeID: 22, Version: 1, GPUs: 2, Status: "authorization", OriginalCID: "cpu", AutoStart: true, AllowSwitch: true}
	must(f.db.Create(&q).Error)
	read := func() model.TrainingRun {
		var rows []model.TrainingRun
		resp := f.call("GET", fmt.Sprintf("/instance/training?ID=%d", inst.ID), token, "", nil, nil)
		expectFileResponse(t, resp, 0, &rows)
		if len(rows) != 1 || strings.Contains(resp.Body.String(), "b3BhcXVl") {
			t.Fatal(resp.Body.String())
		}
		return rows[0]
	}
	before := read()
	if before.Queue == nil || before.Queue.Status != "authorization" || before.Queue.Position != 0 || before.Queue.HeldAt != nil {
		t.Fatal(before.Queue)
	}
	expectFileResponse(t, f.json("POST", "/instance/training", token, map[string]any{"ID": inst.ID, "op": "cancel", "run": run.Run}), 0, nil)
	must(service.ProcessQueue(t.Context()))
	if after := read(); after.Status != "cancelled" || after.StartedAt != nil || after.Queue != nil {
		t.Fatal(after)
	}
}

func TestDualHoldRequiresRemainingAuthorization(t *testing.T) {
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
	inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(22)), ContainerId: ptr("cpu"), ContainerStatus: ptr("running"), ProvisionedSpec: &model.ResourceSpec{CpuCores: 4, MemoryGb: 8}}
	must(f.db.Create(&inst).Error)
	must(f.db.Save(&model.ComputeQuota{OwnerID: owner, ComputeAmounts: model.ComputeAmounts{Running: 1, Instances: 1, GPU: 1, CPU: 12, MemoryGiB: 24}}).Error)
	t.Setenv("MEDAI_TRAINING_KEY_FILE", "")
	now := time.Now().UTC()
	for i, tc := range []struct {
		status string
		until  time.Duration
		reason string
	}{
		{"approved", -time.Minute, "授权"},
		{"revoked", 24 * time.Hour, "授权"},
		{"approved", time.Hour, "授权"},
		{"approved", 24 * time.Hour, "密钥"},
	} {
		must(f.db.Create(&model.GPUGrant{OwnerID: owner, InstanceID: inst.ID, ReviewerID: owner + 1, Status: tc.status, StartsAt: now.Add(-time.Hour), EndsAt: now.Add(tc.until), GPU: 2, CPU: 24, MemoryGiB: 48}).Error)
		run := model.TrainingRun{OwnerID: owner, OwnerUUID: user.UUID.String(), SessionVersion: user.SessionVersion, InstanceID: inst.ID, NodeID: 22, Container: "cpu", Boot: "source", Run: uuid.NewString(), Status: "queued", Cards: 2, Minutes: 720, Action: "cpu", Submission: ptr(fmt.Sprintf("%064x", i+1)), DeferredCommand: []byte("opaque")}
		must(f.db.Create(&run).Error)
		q := model.GPURequest{TrainingRunID: run.ID, OwnerID: owner, OwnerUUID: user.UUID.String(), SessionVersion: user.SessionVersion, InstanceID: inst.ID, NodeID: 22, Version: 1, GPUs: 2, Status: "held", OriginalCID: "cpu", OriginalRun: "source", AutoStart: true, AllowSwitch: true, Deadline: ptr(now.Add(10 * time.Minute)), Extra: model.ComputeAmounts{GPU: 2, CPU: 20, MemoryGiB: 40}}
		must(f.db.Create(&q).Error)
		for range 2 {
			must(service.ProcessQueue(t.Context()))
		}
		var rows []model.TrainingRun
		expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/training?ID=%d", inst.ID), token, "", nil, nil), 0, &rows)
		if len(rows) != i+1 || rows[0].Run != run.Run || rows[0].Status != "interrupted" || rows[0].StartedAt != nil || rows[0].Queue != nil || !strings.Contains(rows[0].Result, tc.reason) {
			t.Fatal(tc, rows)
		}
		var report struct{ Requests []model.GPURequest }
		expectFileResponse(t, f.call("GET", "/instance/gpuQueue", token, "", nil, nil), 0, &report)
		if len(report.Requests) != i+1 || report.Requests[0].Status != "failed" || report.Requests[0].FinishedAt == nil {
			t.Fatal(report)
		}
	}
}
