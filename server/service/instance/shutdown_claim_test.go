package instance

import (
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestShutdownClaim(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if err := db.AutoMigrate(&model.Instance{}, &model.ShutdownPlan{}); err != nil {
		t.Fatal(err)
	}
	owner, node, cid, running := int64(2), int64(3), "cid", "running"
	inst := model.Instance{UserId: &owner, NodeId: &node, ContainerId: &cid, ContainerStatus: &running}
	if err := db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	plan := model.ShutdownPlan{InstanceID: inst.ID, At: now, Status: "pending", Revision: "current", Reminded: true}
	if err := db.Create(&plan).Error; err != nil {
		t.Fatal(err)
	}
	claim := func(p model.ShutdownPlan, at time.Time) error {
		return db.Transaction(func(tx *gorm.DB) error { return commitShutdown(tx, inst, p, at) })
	}
	stale := plan
	stale.Revision = "old"
	if claim(stale, now) == nil || claim(plan, now.Add(-time.Second)) == nil || claim(plan, now.Add(3*time.Minute)) == nil {
		t.Fatal("stale plan claimed")
	}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if claim(plan, now) == nil {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatal("duplicate or lost claim", successes.Load())
	}
	if err := db.First(&inst, inst.ID).Error; err != nil || *inst.ContainerStatus != "stopping" {
		t.Fatal(err, inst)
	}
}

func TestShutdownQuiet(t *testing.T) {
	now := time.Now()
	s := model.ActivitySample{Run: "one", At: now, CPU: new(float64), IO: new(uint64), Tasks: new(bool), GPUState: "none"}
	a := model.Activity{History: []model.ActivitySample{s, s}}
	a.History[0].At = now.Add(-30 * time.Second)
	if !shutdownQuiet(a, now, "one") || shutdownQuiet(a, now, "two") || shutdownQuiet(a, now.Add(time.Minute), "one") {
		t.Fatal("incorrect generation or sample age")
	}
	for _, change := range []func(*model.ActivitySample){
		func(s *model.ActivitySample) { s.Tasks = nil }, func(s *model.ActivitySample) { s.Tasks = new(bool); *s.Tasks = true },
		func(s *model.ActivitySample) { s.Sessions = 1 }, func(s *model.ActivitySample) { s.GPUState = "missing" },
		func(s *model.ActivitySample) { s.IO = new(uint64); *s.IO = 9 }, func(s *model.ActivitySample) { s.CPU = nil },
	} {
		a.History[1] = s
		change(&a.History[1])
		if shutdownQuiet(a, now, "one") {
			t.Fatal("active or incomplete sample accepted")
		}
	}
}
