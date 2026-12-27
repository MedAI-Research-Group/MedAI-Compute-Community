//go:build linux

package modellibrary_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	lib "github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func library(t *testing.T) (*gorm.DB, string) {
	t.Helper()
	root := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(root, "models.db")))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { sqlDB.Close() })
	if err = db.AutoMigrate(&lib.Model{}, &lib.Version{}, &lib.Review{}); err != nil {
		t.Fatal(err)
	}
	return db, root
}

func example() lib.Delivery {
	return lib.Delivery{TaskID: 1, OwnerID: 7, Name: "实验权重", Version: "v1", Visibility: "private", Source: "local", Size: 3,
		Files: []lib.File{{Path: "weight.pt", Size: 3, SHA256: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}}}
}

func putWeight(t *testing.T, root string) {
	t.Helper()
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "weight.pt"), []byte("abc"), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestApprovedModelDelivery(t *testing.T) {
	db, root := library(t)
	ctx := context.Background()
	task := example()
	dest, err := lib.Plan(db, task)
	if err != nil {
		t.Fatal(err)
	}
	putWeight(t, filepath.Join(root, dest))
	if _, err := lib.Register(ctx, db, task, root); err == nil {
		t.Fatal("unapproved task was registered")
	}
	task.ApprovedBy = 9
	task.Destination = dest
	task.Verified = true
	id, err := lib.Register(ctx, db, task, root)
	if err != nil || id == 0 {
		t.Fatalf("register: %d %v", id, err)
	}
	if next, err := lib.Register(ctx, db, task, root); err != nil || next != id {
		t.Fatalf("replayed receipt: %d %v", next, err)
	}
	task.OwnerID = 8
	if _, err := lib.Register(ctx, db, task, root); err == nil {
		t.Fatal("another account reused a receipt")
	}
	task.OwnerID = 7
	task.TaskID = 2
	if _, err := lib.Plan(db, task); err == nil {
		t.Fatal("new model with same name allowed")
	}
	task.ModelID = 1
	if _, err := lib.Plan(db, task); err == nil {
		t.Fatal("duplicate version allowed")
	}
	task.Version = "v2"
	task.Destination, err = lib.Plan(db, task)
	if err != nil {
		t.Fatal(err)
	}
	putWeight(t, filepath.Join(root, task.Destination))
	task.Files[0].SHA256 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := lib.Register(ctx, db, task, root); err == nil {
		t.Fatal("changed content registered")
	}
}
