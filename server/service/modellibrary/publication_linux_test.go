package modellibrary_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/checkpoint"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	lib "github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"gorm.io/gorm"
)

func collection(t *testing.T, scope instance.DatasetVisibility, owner uint) string {
	t.Helper()
	s, err := filemanager.OpenDatasets(scope, owner, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	return s.LibraryRoot()
}

func noUpload(*gorm.DB, uint, map[string]bool) (bool, error) { return false, nil }

func TestBackgroundModelPublication(t *testing.T) {
	db, root := library(t)
	if err := db.AutoMigrate(&system.SysOperationRecord{}, &instance.Instance{}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EVAL_DATASETS_ROOT", root)
	private := collection(t, instance.DatasetPrivate, 7)
	public := collection(t, instance.DatasetPublic, 0)
	task := example()
	task.ApprovedBy, task.Verified = 99, true
	task.Destination, _ = lib.Plan(db, task)
	putWeight(t, filepath.Join(private, task.Destination))
	id, err := lib.Register(t.Context(), db, task, private)
	if err != nil {
		t.Fatal(err)
	}
	r, err := lib.Apply(db, 7, lib.Application{VersionID: id})
	if err != nil {
		t.Fatal(err)
	}
	sibling := task
	sibling.ModelID, sibling.TaskID, sibling.Version = r.ModelID, 2, "v2"
	sibling.Destination, err = lib.Plan(db, sibling)
	if err != nil {
		t.Fatal(err)
	}
	putWeight(t, filepath.Join(private, sibling.Destination))
	siblingID, err := lib.Register(t.Context(), db, sibling, private)
	if err != nil {
		t.Fatal(err)
	}
	request, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	if err := lib.QueuePublication(db.WithContext(request), 99, r.ID, "approve"); err != nil {
		t.Fatal(err)
	}
	disconnect()
	check := func(status, stage string) {
		t.Helper()
		rows, err := lib.Reviews(db)
		if err != nil || len(rows) != 1 || rows[0].Status != status || rows[0].Stage != stage ||
			rows[0].FileCount != 1 || len(rows[0].Files) != 0 {
			t.Fatalf("unexpected review %+v %v", rows, err)
		}
	}
	check("publishing", "queued")
	worker, stop := context.WithCancel(t.Context())
	defer stop()
	lib.ProcessPublications(worker, db, func(context.Context, int64, func(context.Context, string, lib.UploadCheck) error) error {
		check("publishing", "checking")
		stop()
		return worker.Err()
	})
	check("publishing", "queued")
	partial := filepath.Join(public, ".models", "review-1")
	putWeight(t, partial)
	count := 0
	space := func(ctx context.Context, size int64, fn func(context.Context, string, lib.UploadCheck) error) error {
		count++
		if _, err := os.Stat(partial); !os.IsNotExist(err) || size != 3 {
			t.Fatal("interrupted copy still charged", err, size)
		}
		return fn(ctx, public, noUpload)
	}
	lib.ProcessPublications(t.Context(), db, space)
	check("published", "")
	lib.ProcessPublications(t.Context(), db, space)
	if count != 1 {
		t.Fatal("duplicate publication")
	}
	if _, err := os.Stat(filepath.Join(private, task.Destination)); !os.IsNotExist(err) {
		t.Fatal("private files retained after background publication", err)
	}
	if _, err := lib.Receipt(db, task); err == nil {
		t.Fatal("retired transfer receipt still usable")
	}
	if _, err := lib.ResolveMounts(db, 7, []uint{siblingID}); err != nil {
		t.Fatal("publication affected another private version", err)
	}
}

func TestModelPublicationIsolation(t *testing.T) {
	db, root := library(t)
	if err := db.AutoMigrate(&instance.Instance{}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EVAL_DATASETS_ROOT", root)
	private := collection(t, instance.DatasetPrivate, 7)
	public := collection(t, instance.DatasetPublic, 0)
	task := example()
	task.Source = "workspace"
	task.Files[0].Path = "weight.safetensors"
	task.Training = &checkpoint.Index{Run: "private-experiment", Size: 3, Path: task.Files[0].Path, SHA256: task.Files[0].SHA256}
	task.ApprovedBy = 99
	task.Verified = true
	task.Destination, _ = lib.Plan(db, task)
	dir := filepath.Join(private, task.Destination)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, task.Files[0].Path), []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	id, err := lib.Register(t.Context(), db, task, private)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lib.ResolveMounts(db, 8, []uint{id}); err == nil {
		t.Fatal("other member mounted private version")
	}
	mounts, err := lib.ResolveMounts(db, 7, []uint{id})
	if err != nil || len(mounts) != 1 || !strings.HasPrefix(mounts[0].Target, "/models/private/") {
		t.Fatal(mounts, err)
	}
	in := lib.Application{VersionID: id, Source: "synthetic", License: "CC0", Purpose: "training", Restrictions: "none"}
	if _, err := lib.Apply(db, 8, in); err == nil {
		t.Fatal("other member submitted a review")
	}
	r, err := lib.Apply(db, 7, in)
	if err != nil {
		t.Fatal(err)
	}
	if !r.MoveOnPublish {
		t.Fatal("new application did not record the move")
	}
	if _, _, err := lib.ReviewFile(db, r.ID, "../weight.safetensors"); err == nil {
		t.Fatal("opened outside manifest")
	}
	f, _, err := lib.ReviewFile(db, r.ID, "weight.safetensors")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	first := make([]byte, 1)
	if n, err := f.Read(first); err != nil || n != 1 || first[0] != 'a' {
		t.Fatal("cannot begin review download", err)
	}
	unavailable := func(context.Context, int64, func(context.Context, string, lib.UploadCheck) error) error {
		return errors.New("no space")
	}
	if err = lib.Decide(t.Context(), db, 99, r.ID, "approve", "", unavailable); err == nil {
		t.Fatal("approved without public space")
	}
	if n, err := f.Read(first); n != 0 || err == nil {
		t.Fatal("active download continued after review ended")
	}
	if _, _, err = lib.ReviewFile(db, r.ID, "weight.safetensors"); err == nil {
		t.Fatal("verification grant outlived review")
	}
	if got, err := lib.List(db, 8, false); err != nil || len(got) != 0 {
		t.Fatalf("leaked draft: %v %v", got, err)
	}
	if err := lib.Remove(db, 7, false, 1, id, noUpload); err == nil {
		t.Fatal("deleted retryable source")
	}
	uploading := lib.UploadCheck(noUpload)
	space := func(_ context.Context, n int64, fn func(context.Context, string, lib.UploadCheck) error) error {
		if n != 3 {
			t.Fatal(n)
		}
		return fn(t.Context(), public, uploading)
	}
	// An instance can acquire the private version after the application.
	bound := instance.Instance{ModelMounts: mounts}
	if err := db.Create(&bound).Error; err != nil {
		t.Fatal(err)
	}
	checkBlocked := func(reason string) {
		t.Helper()
		if err := lib.Decide(t.Context(), db, 99, r.ID, "retry", "", space); err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatalf("expected publication to be blocked by %s, got %v", reason, err)
		}
		if list, err := lib.List(db, 7, false); err != nil || len(list) != 1 || list[0].Visibility != "private" || list[0].Versions[0].ReviewStatus != "failed" {
			t.Fatal("failed publication changed catalogs", list, err)
		}
		if _, err := os.Stat(filepath.Join(dir, task.Files[0].Path)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(public, ".models", "review-1")); !os.IsNotExist(err) {
			t.Fatal("blocked publication left a duplicate", err)
		}
	}
	checkBlocked("实例")
	if err := db.Delete(&bound).Error; err != nil {
		t.Fatal(err)
	}
	uploading = func(_ *gorm.DB, modelID uint, keys map[string]bool) (bool, error) {
		return modelID == r.ModelID && keys["task-1"], nil
	}
	checkBlocked("传输")
	uploading = noUpload
	if err := db.Model(&r).Update("move_on_publish", false).Error; err != nil {
		t.Fatal(err)
	}
	checkBlocked("旧申请")
	if err := db.Model(&r).Update("move_on_publish", true).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = lib.Decide(t.Context(), db, 99, r.ID, "retry", "", space); err != nil {
			t.Fatal(err)
		}
	}
	privateList, err := lib.List(db, 7, false)
	if err != nil || len(privateList) != 1 || privateList[0].Visibility != "public" || len(privateList[0].Versions) != 1 {
		t.Fatal(privateList, err)
	}
	if _, err := lib.Apply(db, 7, in); err == nil {
		t.Fatal("retired private version can be published again")
	}
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("private version retained")
	}
	got, err := lib.List(db, 8, false)
	if err != nil || len(got) != 1 || len(got[0].Versions) != 1 {
		t.Fatal(got, err)
	}
	published := got[0].Versions[0]
	if published.Training != nil || published.Source != in.Source || published.ID == id {
		t.Fatal(published)
	}
	refs, err := lib.ResolveMounts(db, 8, []uint{published.ID})
	if err != nil || len(refs) != 1 {
		t.Fatal(refs, err)
	}
	b, err := os.ReadFile(filepath.Join(refs[0].Source, "weight.safetensors"))
	if err != nil || string(b) != "abc" {
		t.Fatal(string(b), err)
	}
	i := instance.Instance{ModelMounts: refs}
	if err = db.Create(&i).Error; err != nil {
		t.Fatal(err)
	}
	if err = lib.Remove(db, 99, true, got[0].ID, 0, noUpload, published.ID); err == nil {
		t.Fatal("deleted referenced version")
	}
	if err := db.Delete(&i).Error; err != nil {
		t.Fatal(err)
	}
	if err = lib.Remove(db, 99, true, got[0].ID, 0, noUpload, published.ID+1); err == nil {
		t.Fatal("accepted a stale version set")
	}
	if err = lib.Remove(db, 99, true, got[0].ID, 0, noUpload, published.ID); err != nil {
		t.Fatal(err)
	}
	history, err := lib.Reviews(db)
	if err != nil || len(history) != 1 || history[0].Status != "removed" || history[0].FileCount != 1 {
		t.Fatal(history, err)
	}
	if _, err := os.Stat(refs[0].Source); !os.IsNotExist(err) {
		t.Fatal("public files retained", err)
	}
}

func TestCleanupResumesAcrossUnavailableCollections(t *testing.T) {
	db, root := library(t)
	t.Setenv("EVAL_DATASETS_ROOT", root)
	private := collection(t, instance.DatasetPrivate, 7)
	public := collection(t, instance.DatasetPublic, 0)
	create := func(base, key, pool string, owner uint) {
		putWeight(t, filepath.Join(base, ".models", key))
		row := lib.Version{ModelID: 1, Version: key, Directory: key, TaskKey: key, CleanupPool: pool, CleanupOwner: owner}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		if pool != "" {
			if err := db.Delete(&row).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	create(private, "task-11", "private", 7)
	create(public, "review-12", "public", 0)
	create(public, "task-13", "", 0)
	// Simulate downtime between a committed removal and the first cleanup.
	if err := os.Rename(private, private+".offline"); err != nil {
		t.Fatal(err)
	}
	lib.ProcessCleanup(t.Context(), db)
	check := func(pending int64) {
		t.Helper()
		var n int64
		if err := db.Unscoped().Model(&lib.Version{}).Where("cleanup_pool <> ''").Count(&n).Error; err != nil || n != pending {
			t.Fatal(n, err)
		}
		if _, err := os.Stat(filepath.Join(public, ".models", "review-12")); !os.IsNotExist(err) {
			t.Fatal("public deletion blocked by private failure", err)
		}
		if _, err := os.Stat(filepath.Join(public, ".models", "task-13", "weight.pt")); err != nil {
			t.Fatal("live version damaged", err)
		}
	}
	check(1)
	if err := os.Rename(private+".offline", private); err != nil {
		t.Fatal(err)
	}
	lib.ProcessCleanup(t.Context(), db)
	lib.ProcessCleanup(t.Context(), db)
	check(0)
	if _, err := os.Stat(filepath.Join(private, ".models", "task-11")); !os.IsNotExist(err) {
		t.Fatal("retry missed private version", err)
	}
}
