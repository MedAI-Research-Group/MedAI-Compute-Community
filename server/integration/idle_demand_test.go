package integration

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

func demandFixture(t *testing.T) (contentionFixture, service.QueueInput) {
	t.Helper()
	const device = "GPU-12345678-aaaa-aaaa-aaaa-000000000000"
	f := newContentionFixture(t, 3, func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			fmt.Fprint(w, `[{"Id":"fixture0"}]`)
		case strings.HasSuffix(r.URL.Path, "/containers/fixture0/json"):
			fmt.Fprint(w, `{"Id":"fixture0","State":{"Status":"running","Running":true,"StartedAt":"boot"},"HostConfig":{"DeviceRequests":[{"Driver":"nvidia","DeviceIDs":["`+device+`"]}]}}`)
		default:
			return false
		}
		return true
	})
	f.free(t, 1)
	var inst model.Instance
	if err := f.db.First(&inst, f.members[0].id).Error; err != nil {
		t.Fatal(err)
	}
	inst.ContainerStatus = ptr("running")
	inst.ProvisionedSpec.GpuCount = 1
	inst.ProvisionedSpec.CpuCores = 12
	inst.ProvisionedSpec.MemoryGb = 24
	inst.GPUDeviceIDs = []string{device}
	if err := f.db.Save(&inst).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := service.SyncGPUAllocation(f.db, inst, now.Add(-time.Hour), "running"); err != nil {
		t.Fatal(err)
	}
	var a model.GPUAllocation
	if err := f.db.Where("instance_id = ?", inst.ID).First(&a).Error; err != nil {
		t.Fatal(err)
	}
	zero := 0.0
	var samples []model.GPUReading
	for i := 0; i <= 60; i++ {
		samples = append(samples, model.GPUReading{AllocationID: a.ID, At: now.Add(-time.Duration(i) * 30 * time.Second), Run: "boot", Utilization: &zero, Memory: &zero})
	}
	if err := f.db.Create(&samples).Error; err != nil {
		t.Fatal(err)
	}
	return f, service.QueueInput{Action: "join", RequestID: "demand", GPUs: 1, IdleCandidate: service.IdleCandidateToken(a, "boot")}
}

func TestIdleDemandFreeFirst(t *testing.T) {
	f, in := demandFixture(t)
	f.free(t, 2)
	m := f.members[1]
	f.change(t, m, in, 0)
	f.change(t, m, in, 0)
	held := f.request(t, m, "held")
	if held.Deadline == nil {
		t.Fatal("missing claim deadline")
	}
	f.change(t, m, service.QueueInput{Action: "cancel", RequestID: "cancel", ID: held.ID, Version: held.Version}, 0)
	f.request(t, m, "cancelled")
}

func TestIdleDemandProtectedQueue(t *testing.T) {
	f, in := demandFixture(t)
	first, second := f.members[1], f.members[2]
	bad := in
	bad.IdleCandidate = strings.Repeat("0", 64)
	f.change(t, first, bad, 7)
	f.change(t, first, in, 0)
	f.change(t, second, in, 0)
	// Missing instance activity evidence protects the owner even with 30m of idle GPU readings.
	f.request(t, first, "queued")
	if f.request(t, second, "queued").Ahead != 1 {
		t.Fatal("new request bypassed earlier demand")
	}
	f.free(t, 2)
	f.tick(t)
	f.request(t, first, "held")
	f.request(t, second, "queued")
}

func TestIdleDemandExempt(t *testing.T) {
	f, in := demandFixture(t)
	if err := service.SetIdlePolicy(t.Context(), model.IdlePolicy{WindowMinutes: 5, IdleMinutes: 25, GraceMinutes: 30, ExemptIDs: []uint{f.members[0].id}}); err != nil {
		t.Fatal(err)
	}
	f.change(t, f.members[1], in, 7)
}
