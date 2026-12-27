package integration

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/google/uuid"
)

func TestTrainingWithdrawalDuringAutoStart(t *testing.T) {
	// TestHeldTrainingWithdrawal covers withdrawal first. Here the scheduler
	// owns admission first, and a missing key stops it before a real switch.
	t.Setenv("MEDAI_TRAINING_KEY_FILE", "")
	f := newFileFixture(t)
	owner, token := f.memberLogin(t)(1)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var u system.SysUser
	must(f.db.First(&u, owner).Error)
	inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(22)), ContainerId: ptr("cpu"), ContainerStatus: ptr("running"), ProvisionedSpec: &model.ResourceSpec{CpuCores: 4, MemoryGb: 8}}
	must(f.db.Create(&inst).Error)
	run := model.TrainingRun{
		OwnerID: owner, OwnerUUID: u.UUID.String(), SessionVersion: u.SessionVersion, InstanceID: inst.ID, NodeID: 22,
		Run: uuid.NewString(), Status: "queued", Action: "keep", Notification: "local", Container: "cpu", Boot: "original", Cards: 1,
		Submission: ptr(strings.Repeat("a", 64)), DeferredCommand: []byte("opaque"),
	}
	must(f.db.Create(&run).Error)
	now := time.Now().UTC()
	q := model.GPURequest{
		TrainingRunID: run.ID, OwnerID: owner, OwnerUUID: run.OwnerUUID, SessionVersion: u.SessionVersion, InstanceID: inst.ID, NodeID: 22,
		Version: 2, GPUs: 1, AutoStart: true, AllowSwitch: true, OriginalCID: "cpu", OriginalRun: "original",
		Status: "held", HeldAt: &now, Deadline: ptr(now.Add(time.Minute)),
	}
	must(f.db.Create(&q).Error)
	entered, withdraw := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	var once sync.Once
	go func() {
		done <- service.ProcessQueueWithClock(t.Context(), func() time.Time {
			once.Do(func() { close(entered); <-withdraw })
			return now
		})
	}()
	<-entered
	close(withdraw)
	err := service.ChangeTraining(t.Context(), owner, service.TrainingChange{ID: inst.ID, Run: run.Run, Op: "cancel"})
	must(<-done)
	if err == nil {
		t.Fatal("withdrawal replaced the scheduler decision")
	}
	must(service.ProcessQueue(t.Context()))
	var queue struct{ Requests []model.GPURequest }
	expectFileResponse(t, f.json("GET", "/instance/gpuQueue", token, nil), 0, &queue)
	if len(queue.Requests) != 1 || queue.Requests[0].Status != "failed" || queue.Requests[0].FinishedAt == nil {
		t.Fatal(queue)
	}
	var rows []model.TrainingRun
	expectFileResponse(t, f.json("GET", fmt.Sprintf("/instance/training?ID=%d", inst.ID), token, nil), 0, &rows)
	if len(rows) != 1 || rows[0].Run != run.Run || rows[0].Status != "interrupted" || rows[0].StartedAt != nil || rows[0].FinishedAt == nil || !strings.Contains(rows[0].Result, "密钥") {
		t.Fatal(rows)
	}
	report, err := service.GPUUsageReport(f.db, service.UsageFilter{Viewer: owner, From: now.Add(-time.Minute), To: now.Add(time.Minute)})
	must(err)
	if report.CardHours != 0 {
		t.Fatal(report)
	}
}
