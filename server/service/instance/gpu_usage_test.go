package instance

import (
	"math"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestGPUUsageTimeline(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(db.AutoMigrate(&model.GPUAllocation{}, &model.GPUReading{}, &model.GPUReportGrant{}, &system.SysOperationRecord{}, &model.GPURequest{}))

	start := time.Date(2026, 1, 31, 23, 30, 0, 0, usageZone).UTC()
	owner, node := int64(12), int64(3)
	inst := model.Instance{UserId: &owner, NodeId: &node, GPUDeviceIDs: []string{"0", "1", "1"}}
	inst.ID = 7
	sync := func(minutes int, state string) {
		check(SyncGPUAllocation(db, inst, start.Add(time.Duration(minutes)*time.Minute), state))
	}
	sync(0, "running")
	sync(0, "running")
	sync(5, "pending")
	sync(10, "running")
	inst.GPUDeviceIDs = []string{"1", "2"}
	sync(60, "running")
	sync(95, "pending")
	sync(90, "released")
	sync(95, "pending")
	sync(90, "released")
	sync(0, "running")
	var allocations []model.GPUAllocation
	check(db.Order("device").Find(&allocations).Error)
	if len(allocations) != 3 || RecentCardHours(db, 12, start) != 3 {
		t.Fatalf("allocation mismatch %+v", allocations)
	}
	add := func(second int, util float64, run string) {
		check(saveGPUReading(db, model.GPUReading{AllocationID: allocations[0].ID, At: start.Add(time.Duration(second) * time.Second), Run: run, Utilization: &util, Memory: &util}))
	}
	add(0, 10, "a")
	add(50, 0, "a")
	add(60, 5, "b")
	add(180, 10, "b")
	check(saveGPUReading(db, model.GPUReading{AllocationID: allocations[0].ID, At: start.Add(20 * time.Second)}))
	add(20, 60, "a")
	add(20, 60, "a")
	held, finished := start.Add(time.Minute).Local(), start.Add(4*time.Minute).Local()
	check(db.Create(&model.GPURequest{OwnerID: 12, InstanceID: 7, NodeID: 3, CreatedAt: start.Local(), HeldAt: &held, FinishedAt: &finished, Status: "expired", GPUs: 2}).Error)
	check(db.Create(&model.GPURequest{OwnerID: 12, InstanceID: 7, NodeID: 3, CreatedAt: start.Local(), StartsAt: &held, FinishedAt: &finished, Status: "cancelled", GPUs: 2}).Error)
	report := func(a, b time.Time) GPUReport {
		r, e := GPUUsageReport(db, UsageFilter{From: a, To: b, Viewer: 12})
		check(e)
		return r
	}
	r := report(start, start.Add(2*time.Hour))
	if r.CardHours != 3 || r.Utilization == nil || math.Abs(*r.Utilization-40) > 1e-8 || math.Abs(r.SampleHours*3600-50) > 1e-6 || r.HoldMinutes != 3 || r.WaitMinutes != 1 {
		t.Fatalf("%+v", r)
	}
	if report(start, start.Add(30*time.Minute)).CardHours != 1 || report(start.Add(30*time.Minute), start.Add(2*time.Hour)).CardHours != 2 {
		t.Fatal("month boundary")
	}
	if !strings.Contains(string(r.CSV()), "未使用预约") {
		t.Fatal("missing booking")
	}
	f := UsageFilter{From: start, To: start.Add(2 * time.Hour), Viewer: 13, Owner: 12}
	if _, err := GPUUsageReport(db, f); err != ErrGPUReportDenied {
		t.Fatal("cross-owner read", err)
	}
	check(db.AutoMigrate(&system.SysUser{}, &model.StorageSnapshot{}, &model.TrainingRun{}))
	for _, id := range []uint{12, 13} {
		u := system.SysUser{AuthorityId: system.MedAIMemberAuthority, Enable: 1}
		u.ID = id
		check(db.Create(&u).Error)
	}
	grant := model.GPUReportGrant{ViewerID: 13, OwnerID: 12}
	check(SetGPUReportGrant(db, 1, grant, true))
	f.Device = "2"
	f.Node = 3
	visible, err := GPUUsageReport(db, f)
	check(err)
	if visible.CardHours != 0.5 || visible.Utilization != nil || len(visible.Rows) != 1 || visible.WaitMinutes != 0 || !strings.Contains(string(visible.CSV()), "0.500000") {
		t.Fatalf("wrong scope %+v", visible)
	}
	check(SetGPUReportGrant(db, 1, grant, false))
	if _, err := GPUUsageReport(db, f); err != ErrGPUReportDenied {
		t.Fatal("grant still active", err)
	}
}

func TestGPUUsageWindow(t *testing.T) {
	now := time.Date(2026, 1, 31, 16, 15, 0, 0, time.UTC)
	week, _, err := GPUUsageWindow("week", "", "", now)
	if err != nil || week.Format(time.DateOnly) != "2026-01-26" {
		t.Fatal(week, err)
	}
	month, _, err := GPUUsageWindow("month", "", "", now)
	if err != nil || now.Sub(month) != 15*time.Minute {
		t.Fatal(month, err)
	}
	a, b, err := GPUUsageWindow("custom", "2026-01-31", "2026-01-31", now)
	if err != nil || b.Sub(a) != 24*time.Hour || !b.Equal(month) {
		t.Fatal(a, b, err)
	}
}
