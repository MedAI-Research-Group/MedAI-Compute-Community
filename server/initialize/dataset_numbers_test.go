package initialize

import (
	"path/filepath"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestDatasetNumberMigration(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "versions.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&instance.DatasetVersion{}); err != nil {
		t.Fatal(err)
	}
	// AutoMigrate leaves the previous unique index on an upgraded installation.
	if err := db.Exec("CREATE UNIQUE INDEX dataset_number ON dataset_versions (dataset_id, number)").Error; err != nil {
		t.Fatal(err)
	}
	v := instance.DatasetVersion{ID: 3, DatasetID: 9, Number: 1, Visibility: instance.DatasetPublic}
	if err := db.Create(&v).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(&v).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrateDatasetNumbers(db); err != nil {
			t.Fatal(err)
		}
	}
	var old instance.DatasetVersion
	if err := db.Unscoped().First(&old, 3).Error; err != nil || old.RetiredID != 3 || !old.DeletedAt.Valid {
		t.Fatalf("missing retirement receipt: %+v, %v", old, err)
	}
	release := instance.DatasetVersion{ID: 5, DatasetID: 9, Number: 1, Visibility: instance.DatasetPublic}
	if err := db.Create(&release).Error; err != nil {
		t.Fatal(err)
	}
	release.ID = 7
	if err := db.Create(&release).Error; err == nil {
		t.Fatal("accepted two live releases of the same number")
	}
}
