package instance

import (
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestWeeklySummary(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	check(err)
	check(db.AutoMigrate(&model.GPUAllocation{}, &model.TrainingRun{}, &model.ResearchBinding{}, &system.SysUser{}))
	sub := "medai-pulse:user:93"
	u := system.SysUser{UUID: uuid.New(), ExternalSub: &sub, ComputeRole: "member", AuthorityId: system.MedAIAuthority("member"), SessionVersion: 3}
	check(db.Create(&u).Error)
	b := model.ResearchBinding{OwnerUUID: u.UUID.String(), WorkspaceID: "7"}
	check(db.Create(&b).Error)
	start := time.Date(2026, 1, 5, 0, 0, 0, 0, usageZone).UTC()
	owner, node := int64(u.ID), int64(2)
	inst := model.Instance{UserId: &owner, NodeId: &node, GPUDeviceIDs: []string{"0", "1"}}
	inst.ID = 1
	check(SyncGPUAllocation(db, inst, start.Add(-time.Hour), "running"))
	check(SyncGPUAllocation(db, inst, start.Add(30*time.Minute), "released"))
	for i, workspace := range []string{"7", "8", "", "7"} {
		end := start.Add(time.Minute)
		if i == 3 {
			end = start
		}
		// A password reset may rotate the session UUID after the run.
		check(db.Create(&model.TrainingRun{OwnerID: u.ID, OwnerUUID: uuid.NewString(), OwnerSubject: sub, Run: uuid.NewString(), CreatedAt: start.Add(-time.Hour), FinishedAt: &end, Status: "success", Metadata: model.RunMetadata{WorkspaceID: workspace}}).Error)
	}
	now := start.AddDate(0, 0, 8)
	s, err := WeeklySummary(db, sub, "7", 3, "2026-01-05", now)
	check(err)
	if s.CardHours != 1 || len(s.Runs) != 1 || s.Runs[0].ID != "1" {
		t.Fatalf("%+v", s)
	}
	var batch []model.TrainingRun
	for i := 0; i < 500; i++ {
		batch = append(batch, model.TrainingRun{OwnerID: u.ID, OwnerSubject: sub, Run: uuid.NewString(), CreatedAt: start, Status: "running", Metadata: model.RunMetadata{WorkspaceID: "7"}})
	}
	check(db.CreateInBatches(batch, 10).Error)
	first, err := WeeklySummary(db, sub, "7", 3, "2026-01-05", now)
	check(err)
	if len(first.Runs) != 500 || first.NextAfter != "503" {
		t.Fatal("missing cursor", first.NextAfter, len(first.Runs))
	}
	last, err := WeeklySummaryPage(db, sub, "7", 3, "2026-01-05", now, 503)
	check(err)
	if last.NextAfter != "" || len(last.Runs) != 1 || last.Runs[0].ID != "504" || last.CardHours != 1 {
		t.Fatal(last)
	}
	check(db.Model(&b).Update("workspace_id", "8").Error)
	if _, err = WeeklySummary(db, sub, "7", 3, "2026-01-05", now); err == nil {
		t.Fatal("old workspace")
	}
	s, err = WeeklySummary(db, sub, "8", 3, "2026-01-05", now)
	check(err)
	if s.CardHours != 0 || len(s.Runs) != 1 || s.Runs[0].ID != "2" {
		t.Fatalf("%+v", s)
	}
}
