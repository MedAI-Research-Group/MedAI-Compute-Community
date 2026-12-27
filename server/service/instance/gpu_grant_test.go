package instance

import (
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"testing"
	"time"
)

func TestGPUGrantLimit(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.AutoMigrate(&model.GPUGrant{}, &system.SysUser{}); err != nil {
		t.Fatal(err)
	}
	sub := "member"
	u := system.SysUser{AuthorityId: 9002, ExternalSub: &sub, ComputeRole: "member", SessionVersion: 1}
	if err = db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Second)
	end := start.Add(time.Hour)
	g := model.GPUGrant{OwnerID: u.ID, InstanceID: 7, GPU: 2, CPU: 24, MemoryGiB: 48, StartsAt: start, EndsAt: end, Status: "approved", ReviewerID: 6}
	if err = db.Create(&g).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		owner, id uint
		at        time.Time
		want      int64
	}{
		{u.ID, 7, start, 2}, {u.ID, 7, start.Add(-time.Second), 0}, {u.ID, 7, end, 0}, {u.ID, 8, start, 0}, {u.ID, 0, start, 0}, {2, 7, start, 0},
	} {
		gpu, cpu, mem := GrantLimit(db, tc.owner, tc.id, tc.at)
		if gpu != tc.want || cpu != tc.want*12 || mem != tc.want*24 {
			t.Fatal(tc, gpu, cpu, mem)
		}
	}

	if err = db.Model(&u).Update("pulse_disabled", true).Error; err != nil {
		t.Fatal(err)
	}
	if gpu, _, _ := GrantLimit(db, u.ID, 7, start); gpu != 0 {
		t.Fatal("disabled identity retained grant")
	}
	if err = db.Model(&u).Updates(map[string]any{"pulse_disabled": false, "authority_id": 9001}).Error; err != nil {
		t.Fatal(err)
	}
	if gpu, _, _ := GrantLimit(db, u.ID, 7, start); gpu != 0 {
		t.Fatal("demoted user retained grant")
	}
}

func TestGPUGrantReview(t *testing.T) {
	path := t.TempDir() + "/grants.db"
	db, err := gorm.Open(sqlite.Open(path))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.AutoMigrate(&model.GPUGrant{}, &model.GPUGrantEvent{}, &system.SysUser{}, &model.Instance{}); err != nil {
		t.Fatal(err)
	}
	for _, role := range []uint{888, 888, 9002} {
		if err = db.Create(&system.SysUser{AuthorityId: role}).Error; err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	req := GrantRequest{Action: "submit", Name: "experiment", GPU: 2, CPU: 24, MemoryGiB: 48, StartsAt: now, EndsAt: now.Add(time.Hour), Purpose: "test"}
	g, err := ChangeGPUGrant(db, 1, true, req)
	if err != nil {
		t.Fatal(err)
	}
	decision := GrantRequest{ID: g.ID, Action: "approve", Reason: "ok"}
	for _, actor := range []uint{1, 3} {
		if _, err = ChangeGPUGrant(db, actor, true, decision); err == nil {
			t.Fatal("unauthorized approval")
		}
	}
	if _, err = ChangeGPUGrant(db, 2, true, decision); err != nil {
		t.Fatal(err)
	}
	if _, err = ChangeGPUGrant(db, 2, true, decision); err == nil {
		t.Fatal("duplicate approval")
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err = sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = gorm.Open(sqlite.Open(path))
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if gpu, _, _ := GrantLimit(db, 1, 0, now); gpu != 2 {
		t.Fatal(gpu)
	}

	other, err := ChangeGPUGrant(db, 1, true, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ChangeGPUGrant(db, 2, true, GrantRequest{Action: "approve", ID: other.ID, Reason: "overlap"}); err == nil {
		t.Fatal("overlapping approval")
	}
	if _, err = ChangeGPUGrant(db, 3, false, GrantRequest{Action: "withdraw", ID: other.ID}); err == nil {
		t.Fatal("withdrew another user's request")
	}
	if _, err = ChangeGPUGrant(db, 1, true, GrantRequest{Action: "withdraw", ID: other.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = ChangeGPUGrant(db, 2, true, GrantRequest{Action: "approve", ID: other.ID, Reason: "late"}); err == nil {
		t.Fatal("approved withdrawn request")
	}
	decision.Action = "revoke"
	if _, err = ChangeGPUGrant(db, 2, true, decision); err != nil {
		t.Fatal(err)
	}
	if gpu, _, _ := GrantLimit(db, 1, 0, now); gpu != 0 {
		t.Fatal(gpu)
	}
}

func TestGPUGrantQuota(t *testing.T) {
	base := model.ComputeAmounts{GPU: 1, CPU: 12, MemoryGiB: 24, Running: 2, Instances: 5}
	limit := WithGrant(base, 2, 24, 48)
	if limit.GPU != 2 || limit.CPU != 24 || limit.MemoryGiB != 48 || limit.Running != 2 || limit.Instances != 5 {
		t.Fatal(limit)
	}
	base.GPU = 0
	if WithGrant(base, 2, 24, 48) != base {
		t.Fatal("disabled GPU quota was bypassed")
	}
	base.GPU = 3
	if WithGrant(base, 2, 24, 48).GPU != 3 {
		t.Fatal("lowered special quota")
	}
}
