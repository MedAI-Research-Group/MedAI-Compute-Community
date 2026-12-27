package instance

import (
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"testing"
	"time"
)

func TestQueueClaimBookingWindow(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	old := global.GVA_DB
	global.GVA_DB = db
	t.Cleanup(func() { global.GVA_DB = old })
	if err := db.AutoMigrate(&model.GPURequest{}); err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-time.Minute)
	mid := start.Add(time.Hour)
	end := mid.Add(time.Hour)
	for _, status := range []string{"booked", "held", "starting"} {
		own := model.GPURequest{ID: 1, NodeID: 7, GPUs: 1, StartsAt: &start, EndsAt: &mid, Status: status}
		next := model.GPURequest{ID: 2, NodeID: 7, GPUs: 1, StartsAt: &mid, EndsAt: &end, Status: "booked"}
		for _, overlap := range []bool{false, true} {
			if overlap {
				at := mid.Add(-time.Second)
				next.StartsAt = &at
			}
			if err := db.Save(&own).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Save(&next).Error; err != nil {
				t.Fatal(err)
			}
			cap := &nodeResources{cards: []GPUCard{{State: "available"}}, cpu: 12, memory: 24}
			if err := reserveQueue(queueContext(t.Context(), 1, false), map[int64]*nodeResources{7: cap}, 0); err != nil {
				t.Fatal(err)
			}
			if (cap.gpuSlots(instanceSpec{}) == 1) == overlap {
				t.Fatalf("status %s, overlap %v, capacity %+v", status, overlap, cap)
			}
		}
	}
}

func TestBackfillBoundaries(t *testing.T) {
	now := time.Now()
	limit := now.Add(time.Hour)
	for _, test := range []struct {
		short bool
		mins  int
		want  bool
	}{{false, 40, false}, {true, 6, false}, {true, 7, true}, {true, 58, true}, {true, 59, false}} {
		end := now.Add(time.Duration(test.mins) * time.Minute)
		job := model.GPURequest{ShortJob: test.short, EndsAt: &end}
		if canBackfill(job, now, limit) != test.want || canBackfill(job, now, time.Time{}) {
			t.Fatal(test)
		}
	}
}
