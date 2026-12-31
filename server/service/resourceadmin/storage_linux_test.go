package resourceadmin

import (
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/datasetlibrary"
	"testing"
)

func TestStorageMoveAdmission(t *testing.T) {
	db, _ := fixture(t)
	t.Setenv("MEDAI_DATASET_SSD", "0")
	if QueueStorage(t.Context(), 2, 5, 6, "ssd") != ErrDenied {
		t.Fatal("member allowed")
	}
	if QueueStorage(t.Context(), 1, 5, 6, "ssd") == nil {
		t.Fatal("offline target")
	}
	var v model.DatasetVersion
	if db.First(&v, 6).Error != nil || v.Storage != "hdd" || v.StorageMove != "" {
		t.Fatal("unexpected placement")
	}
	if err := datasetlibrary.StorageIdle(db, v); err != nil {
		t.Fatal(err)
	}
	state := "stopped"
	row := model.Instance{ContainerStatus: &state, DatasetMounts: []model.DatasetMount{{Visibility: v.Visibility, Reference: v.Reference(), Version: "v1"}}}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if datasetlibrary.StorageIdle(db, v) == nil {
		t.Fatal("stopped binding was ignored")
	}
}
