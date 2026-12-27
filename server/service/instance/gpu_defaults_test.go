package instance

import (
	"encoding/json"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/product"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"strings"
	"testing"
)

func TestGPUDefaults(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.AutoMigrate(&model.ComputeQuota{}, &model.StorageLimit{}, &model.SystemDiskLimit{}, &model.GPUGrantEvent{}, &product.ProductSpec{}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint{0, 5} {
		if err = db.Create(&model.ComputeQuota{OwnerID: id, ComputeAmounts: model.ComputeAmounts{CPU: 16, GPU: 0}}).Error; err != nil {
			t.Fatal(err)
		}
	}
	before, err := PreviewGPUDefaults(db)
	if err != nil || before.Current.GPU != 0 || len(before.Overrides) != 1 || len(before.Add) != 3 {
		t.Fatal(before, err)
	}

	b, err := json.Marshal(before)
	if err != nil || !strings.Contains(string(b), `"ownerId":5`) {
		t.Fatal("override missing account ID", string(b))
	}
	for i, s := range before.Add {
		if *s.GpuCount != int64(i) || *s.CpuCores != []int64{4, 12, 24}[i] || *s.MemoryGb != []int64{8, 24, 48}[i] || !*s.IsOnShelf {
			t.Fatalf("incorrect default preset %d: %#v", i, s)
		}
	}
	if err = SaveGPUDefaults(db, 7, before.Version, 199); err == nil {
		t.Fatal("accepted undersized workspace")
	}
	if err = SaveGPUDefaults(db, 7, before.Version, 500); err != nil {
		t.Fatal(err)
	}
	after, err := PreviewGPUDefaults(db)
	if err != nil || after.Current.GPU != 1 || after.Current.CPU != 12 || after.Current.MemoryGiB != 24 || after.Current.Instances != 5 || after.Current.Running != 2 || after.Workspace != 500 || after.Private != 100 || after.Disk != 100 || after.Overrides[0].GPU != 0 || len(after.Add) != 0 {
		t.Fatal(after, err)
	}
	if err = SaveGPUDefaults(db, 7, before.Version, 300); err == nil {
		t.Fatal("accepted stale preview")
	}
}
