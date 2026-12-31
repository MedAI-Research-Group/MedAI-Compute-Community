package resourceadmin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/datasetlibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	lib "github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

const digest = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"

func fixture(t *testing.T) (*gorm.DB, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("EVAL_DATASETS_ROOT", root)
	db, err := gorm.Open(sqlite.Open(filepath.Join(root, "test.db")))
	if err != nil {
		t.Fatal(err)
	}
	prev, open, reserve := global.GVA_DB, openTarget, reserveSpace
	global.GVA_DB = db
	t.Cleanup(func() {
		global.GVA_DB, openTarget, reserveSpace = prev, open, reserve
		sql, _ := db.DB()
		sql.Close()
	})
	if err = db.AutoMigrate(&Move{}, &system.SysUser{}, &system.SysOperationRecord{}, &model.Instance{}, &model.Dataset{}, &model.DatasetVersion{}, &model.DatasetReview{}, &lib.Model{}, &lib.Version{}, &lib.Review{}, &transfer.Record{}); err != nil {
		t.Fatal(err)
	}
	admin := system.SysUser{Username: "admin", Enable: 1, AuthorityId: system.MedAIAdminAuthority}
	admin.ID = 1
	member := system.SysUser{Username: "member", Enable: 1, AuthorityId: system.MedAIMemberAuthority, ComputeRole: "member", SessionVersion: 1, LocalSelfService: true}
	member.ID = 2
	for _, row := range []any{&admin, &member,
		&model.Dataset{ID: 5, Name: "sample", Visibility: model.DatasetPublic, LastNumber: 1},
		&model.DatasetVersion{ID: 6, DatasetID: 5, Number: 1, Visibility: model.DatasetPublic, Size: 3, FileCount: 1, Manifest: []model.DatasetFile{{Path: "a.txt", Size: 3, SHA256: digest}}},
		&lib.Model{ID: 5, Name: "sample", Visibility: "public"},
		&lib.Version{ID: 6, ModelID: 5, Version: "v1", TaskKey: "review-1", Directory: "review-1", Size: 3, Files: []lib.File{{Path: "w.pt", Size: 3, SHA256: digest}}},
	} {
		if err = db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	pub, err := filemanager.OpenDatasets(model.DatasetPublic, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()
	for _, name := range []string{".medai-versions/6/a.txt", ".models/review-1/w.pt"} {
		p := filepath.Join(pub.LibraryRoot(), name)
		if err = os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(p, []byte("abc"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	openTarget = func(_ context.Context, kind string, owner, dir uint) (*filemanager.Scope, error) {
		if kind != "private" || owner != 2 || dir != 0 {
			t.Fatal("wrong destination")
		}
		return filemanager.OpenDatasets(model.DatasetPrivate, owner, true)
	}
	reserveSpace = func(ctx context.Context, owner uint, size int64, copyFiles func(context.Context) error) error {
		if owner != 2 || size != 3 {
			t.Fatal("wrong reservation", owner, size)
		}
		return copyFiles(ctx)
	}
	return db, pub.LibraryRoot()
}

func request() Change {
	return Change{Action: "private", ID: 5, OwnerID: 2, Visibility: "public", OriginalName: "sample", VersionIDs: []uint{6}}
}

func TestOwnershipAndStaleChanges(t *testing.T) {
	db, _ := fixture(t)
	ctx := t.Context()
	owners, err := Owners(ctx)
	if err != nil || len(owners) != 2 || owners[1].ID != 2 {
		t.Fatal(owners, err)
	}
	for _, kind := range []string{"model", "dataset"} {
		in := request()
		if _, err := Update(ctx, 2, false, kind, in); !errors.Is(err, ErrDenied) {
			t.Fatal("member move", err)
		}
		in.VersionIDs = []uint{7}
		if _, err := Update(ctx, 1, true, kind, in); err != errChanged {
			t.Fatal("stale versions", err)
		}
		edit := Change{ID: 5, Action: "edit", Visibility: "public", OriginalName: "sample", Name: "updated", Description: "说明"}
		if _, err := Update(ctx, 2, false, kind, edit); !errors.Is(err, ErrDenied) {
			t.Fatal("member edit", err)
		}
		if _, err := Update(ctx, 1, true, kind, edit); err != nil {
			t.Fatal(err)
		}
		if _, err := Update(ctx, 1, true, kind, edit); err != errChanged {
			t.Fatal("stale edit", err)
		}
		row, err := lookup(db, kind, 5)
		if err != nil || row.Description != "说明" || row.Name != "updated" {
			t.Fatal(row, err)
		}
	}
}

func TestMovePublicVersions(t *testing.T) {
	db, public := fixture(t)
	ctx := t.Context()
	for _, kind := range []string{"model", "dataset"} {
		job, err := Update(ctx, 1, true, kind, request())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Update(ctx, 1, true, kind, request()); err != errBusy {
			t.Fatal("duplicate submission", err)
		}
		var durable Move
		if err = db.First(&durable, job.ID).Error; err != nil {
			t.Fatal(err)
		}
		process(ctx, db, durable)
		var final Move
		if err = db.First(&final, job.ID).Error; err != nil || final.Status != done {
			t.Fatal(final, err)
		}
		row, err := lookup(db, kind, 5)
		if err != nil || row.Visibility != "private" || row.OwnerID != 2 {
			t.Fatal(row, err)
		}
		edit := Change{ID: 5, Visibility: "private", Action: "edit", Name: "new", OriginalName: "sample"}
		if _, err = Update(ctx, 1, true, kind, edit); !errors.Is(err, ErrDenied) {
			t.Fatal("other private owner", err)
		}
		if _, err = Update(ctx, 2, false, kind, edit); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".medai-versions/6/a.txt", ".models/review-1/w.pt"} {
		if _, err := os.Stat(filepath.Join(public, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("public file retained", err)
		}
		if b, err := os.ReadFile(filepath.Join(public, "../private/2", name)); err != nil || string(b) != "abc" {
			t.Fatal(string(b), err)
		}
	}
	viewer := datasetlibrary.Viewer{ID: 1, Admin: true}
	if _, _, err := viewer.Open(ctx, model.DatasetPublic, 6, 0); err == nil {
		t.Fatal("public version still accessible")
	}
	if _, err := lib.ResolveMounts(db, 1, []uint{6}); err == nil {
		t.Fatal("model visible to previous viewer")
	}
	if _, err := lib.PrepareMounts(db, 2, []uint{6}); err != nil {
		t.Fatal(err)
	}
}

func TestMoveRechecksBindingsAndCleansFailedCopies(t *testing.T) {
	db, public := fixture(t)
	ctx := t.Context()
	job, err := Update(ctx, 1, true, "dataset", request())
	if err != nil {
		t.Fatal(err)
	}
	reserve := reserveSpace
	reserveSpace = func(ctx context.Context, owner uint, size int64, copyFiles func(context.Context) error) error {
		if err := reserve(ctx, owner, size, copyFiles); err != nil {
			return err
		}
		stopped := "stopped"
		return db.Create(&model.Instance{ContainerStatus: &stopped, DatasetMounts: []model.DatasetMount{{Reference: "public:@v/6", Version: "v1", Visibility: model.DatasetPublic}}}).Error
	}
	process(ctx, db, job)
	var result Move
	if err = db.First(&result, job.ID).Error; err != nil || result.Status != failed {
		t.Fatal(result, err)
	}
	if _, err = os.Stat(filepath.Join(public, "../private/2/.medai-versions/6")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("private copy retained", err)
	}
	if b, err := os.ReadFile(filepath.Join(public, ".medai-versions/6/a.txt")); err != nil || string(b) != "abc" {
		t.Fatal("public version changed", err)
	}
	if _, err = Update(ctx, 1, true, "dataset", request()); err == nil {
		t.Fatal("accepted stopped binding")
	}
}

func TestRejectConflictsAndInvalidContent(t *testing.T) {
	db, public := fixture(t)
	ctx := t.Context()
	if err := db.Create(&model.Dataset{ID: 9, Name: "sample", Visibility: model.DatasetPrivate, OwnerID: 2}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := Update(ctx, 1, true, "dataset", request()); err != errConflict {
		t.Fatal(err)
	}
	if err := db.Model(&system.SysUser{}).Where("id = 2").Update("enable", 2).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := Update(ctx, 1, true, "model", request()); err != errAccount {
		t.Fatal(err)
	}
	if err := db.Model(&system.SysUser{}).Where("id = 2").Update("enable", 1).Error; err != nil {
		t.Fatal(err)
	}
	job, err := Update(ctx, 1, true, "model", request())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(public, ".models/review-1/w.pt"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	process(ctx, db, job)
	row, err := lookup(db, "model", 5)
	if err != nil || row.Visibility != "public" || row.OwnerID != 0 {
		t.Fatal(row, err)
	}
	var result Move
	if err = db.First(&result, job.ID).Error; err != nil || result.Status != failed {
		t.Fatal(result, err)
	}
}

func TestRestartAfterSwitchOnlyCleansPublicFiles(t *testing.T) {
	db, public := fixture(t)
	ctx := t.Context()
	job, err := Update(ctx, 1, true, "dataset", request())
	if err != nil {
		t.Fatal(err)
	}
	if err = job.run(ctx, db); err != nil {
		t.Fatal(err)
	}
	// Simulate a restart between the commit and unlink, including a lost
	// acknowledgement from the previous worker.
	if job.transition(db, discard, "late error") {
		t.Fatal("committed move entered rollback")
	}
	var resumed Move
	if err = db.First(&resumed, job.ID).Error; err != nil || resumed.Status != cleanup {
		t.Fatal(resumed, err)
	}
	process(ctx, db, resumed)
	if _, err = os.Stat(filepath.Join(public, ".medai-versions/6")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("public copy not reclaimed", err)
	}
	if b, err := os.ReadFile(filepath.Join(public, "../private/2/.medai-versions/6/a.txt")); err != nil || string(b) != "abc" {
		t.Fatal("private copy lost", err)
	}
}

func TestMoveNeverOverwritesPrivateDirectory(t *testing.T) {
	db, public := fixture(t)
	p := filepath.Join(public, "../private/2/.models/review-1/existing")
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	job, err := Update(t.Context(), 1, true, "model", request())
	if err != nil {
		t.Fatal(err)
	}
	process(t.Context(), db, job)
	if b, err := os.ReadFile(p); err != nil || string(b) != "keep" {
		t.Fatal("existing private files changed", err)
	}
	if row, err := lookup(db, "model", 5); err != nil || row.Visibility != "public" {
		t.Fatal(row, err)
	}
}
