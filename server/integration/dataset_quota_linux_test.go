package integration

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/datasetlibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
)

// The shared project IDs must only be configured on the disposable filesystem
// used by scripts/test-docker-medai-tianqi.sh.
func TestDatasetProjectQuota(t *testing.T) {
	root := os.Getenv("MEDAI_TEST_PROJECT_ROOT")
	if root == "" || os.Getenv("MEDAI_TEST_SYSTEM_DISK") != "supported" {
		t.Skip("requires disposable project quotas")
	}
	if !strings.HasPrefix(root, "/tmp/medai-docker.") || !strings.HasSuffix(root, "/data/medai-quota-test") || filepath.Clean(root) != root || os.Getenv("MEDAI_TEST_ISOLATED_NETWORK") != "1" {
		t.Fatal("requires disposable storage runner")
	}
	dir, err := os.MkdirTemp(root, "datasets-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	f := newFileFixture(t)
	t.Setenv("EVAL_DATASETS_ROOT", dir)
	t.Setenv("MEDAI_PROJECT_QUOTA", "1")
	login := f.memberLogin(t)
	owner, member := login(1)
	_, other := login(2)
	limit := func(kind string) {
		t.Helper()
		expectFileResponse(t, f.json("PUT", "/instance/storageQuota", f.admin, map[string]any{"kind": kind, "ownerId": 0, "limitGiB": 1}), 0, nil)
	}
	limit("private")
	library := func(token, visibility string) datasetlibrary.Library {
		t.Helper()
		var result datasetlibrary.Library
		expectFileResponse(t, f.call("GET", "/instance/datasetLibrary?visibility="+visibility, token, "", nil, nil), 0, &result)
		return result
	}
	const endpoint = "/instance/transfers"
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	for _, name := range []string{"labels/a.txt", "scans/a.txt"} {
		file, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data := archive.Bytes()
	var datasetID, privateID uint
	for n := 1; n <= 2; n++ {
		req := transfer.Request{Action: "submit", Kind: "dataset", Visibility: "private", Source: "local", Confirmed: true, Reason: "synthetic", Name: "Cases", Version: fmt.Sprint(n), Extract: n == 1, ExpandedSize: 128,
			Files: []transfer.File{{Path: "study.zip", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}}}
		if n == 2 {
			req.ResourceID = fmt.Sprint(datasetID)
		}
		var job transfer.Job
		expectFileResponse(t, f.json("POST", endpoint, member, req), 0, &job)
		send := func(code int) {
			t.Helper()
			expectFileResponse(t, f.call("PUT", fmt.Sprintf("%s?id=%d&file=0&offset=0", endpoint, job.ID), member, "application/octet-stream", bytes.NewReader(data), nil), code, nil)
		}
		send(7)
		action := func(token, op string) transfer.Job {
			t.Helper()
			var result transfer.Job
			expectFileResponse(t, f.json("POST", endpoint, token, map[string]any{"id": job.ID, "action": op}), 0, &result)
			return result
		}
		action(f.admin, "approve")
		if library(member, "private").Quota.Reserved < uint64(len(data)) {
			t.Fatal("missing reservation")
		}
		action(member, "start")
		send(0)
		done := action(member, "finish")
		if done.State != "done" || done.Result == "" || action(member, "finish").Result != done.Result {
			t.Fatal("missing receipt")
		}
		private := library(member, "private")
		if len(private.Datasets) != 1 || len(private.Datasets[0].Versions) != n || private.Quota.Reserved != 0 || len(library(other, "private").Datasets) > 0 {
			t.Fatal("wrong catalog or reservation")
		}
		datasetID = private.Datasets[0].ID
		version := private.Datasets[0].Versions[0]
		if n == 1 {
			privateID = version.ID
		}
		path, want := "study.zip", string(data)
		if n == 1 {
			path, want = "labels/a.txt", "labels/a.txt"
		}
		file := datasetScopeFiles("raw", "private", path) + fmt.Sprintf("&versionId=%d", version.ID)
		if f.call("GET", file, member, "", nil, nil).Body.String() != want {
			t.Fatal("incorrect transfer content")
		}
	}
	var review model.DatasetReview
	const reviewURL = "/instance/datasetReview"
	apply := func(id uint) {
		t.Helper()
		expectFileResponse(t, f.json("POST", reviewURL, member, map[string]any{"versionId": id, "source": "fixture", "license": "CC0", "purpose": "validation", "restrictions": "none"}), 0, &review)
	}
	apply(privateID)
	decide := func(action string, code int) {
		t.Helper()
		expectFileResponse(t, f.json("PUT", reviewURL, f.admin, map[string]any{"id": review.ID, "action": action}), code, nil)
	}
	decide("approve", 7)
	if len(library(other, "public").Datasets) > 0 {
		t.Fatal("unmetered public copy")
	}
	limit("public")
	ref := model.DatasetVersion{ID: privateID, Visibility: model.DatasetPrivate}
	stopped := model.Instance{UserId: ptr(int64(owner)), ContainerStatus: ptr("exited"), MountedDatasets: []string{ref.Reference()}}
	if err := filemanager.WithDatasetDirectories(owner, false, stopped.MountedDatasets, func(bindings []model.DatasetMount) error {
		stopped.DatasetMounts = bindings
		return f.db.Create(&stopped).Error
	}); err != nil {
		t.Fatal(err)
	}
	decide("retry", 7)
	if len(library(other, "public").Datasets) != 0 || len(library(member, "private").Datasets[0].Versions) != 2 {
		t.Fatal("mounted private version must block publication")
	}
	if err := f.db.Delete(&stopped).Error; err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.json("PUT", reviewURL, f.admin, map[string]any{"id": review.ID, "action": "retry", "background": true}), 0, &review)
	if review.Status != "publishing" {
		t.Fatal("expected durable publication", review.Status)
	}
	// A fresh worker can finish the request without the original browser.
	datasetlibrary.ProcessPublications(t.Context())
	decide("approve", 0)
	scope, err := filemanager.OpenDatasets(model.DatasetPrivate, owner, false)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	if version, err := scope.OpenDatasetVersion(privateID); err == nil {
		version.Close()
		t.Fatal("private files retained after publication")
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	// Recreate the state between committing the catalog and reclaiming the
	// private directory. Recovery must not require a visit to the private library.
	retired := filepath.Join(scope.LibraryRoot(), filemanager.DatasetVersionDirectory(privateID))
	if err := os.Mkdir(retired, 0700); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Unscoped().Model(&model.DatasetVersion{}).Where("id = ? AND deleted_at IS NOT NULL", privateID).
		Select("Manifest").Updates(model.DatasetVersion{Manifest: []model.DatasetFile{}}).Error; err != nil {
		t.Fatal(err)
	}
	datasetlibrary.ProcessPublications(t.Context())
	if _, err := os.Stat(retired); !os.IsNotExist(err) {
		t.Fatal("worker did not finish private cleanup", err)
	}
	public := library(other, "public")
	if len(public.Datasets) != 1 || len(public.Datasets[0].Versions) != 1 || public.Datasets[0].Versions[0].Number != 1 {
		t.Fatal("published wrong versions")
	}
	private := library(member, "private")
	if len(private.Datasets) != 1 || len(private.Datasets[0].Versions) != 1 || private.Datasets[0].Versions[0].Number != 2 {
		t.Fatal("publication must retire only the selected private version")
	}
	original := public.Datasets[0].Versions[0]
	file := datasetScopeFiles("raw", "public", "scans/a.txt") + fmt.Sprintf("&versionId=%d", original.ID)
	if f.call("GET", file, other, "", nil, nil).Body.String() != "scans/a.txt" {
		t.Fatal("public data unavailable after private cleanup")
	}
	apply(private.Datasets[0].Versions[0].ID)
	decide("approve", 0)
	if remaining := library(member, "private"); len(remaining.Datasets) != 0 || remaining.Quota.DatasetUsed != 0 {
		t.Fatal("last publication left private data behind")
	}
	versions := library(other, "public").Datasets[0].Versions
	if len(versions) != 2 || versions[0].Number != 2 || versions[1].ID != original.ID {
		t.Fatal("second publication changed the previous public version")
	}
	var impact datasetlibrary.Impact
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/datasetImpact?datasetId=%d&versionId=%d", original.DatasetID, original.ID), f.admin, "", nil, nil), 0, &impact)
	expectFileResponse(t, f.json("DELETE", "/instance/datasetLibrary", f.admin, map[string]any{"datasetId": original.DatasetID, "versionId": original.ID, "confirmation": impact.Confirmation}), 0, nil)
	if len(library(member, "private").Datasets) != 0 || len(library(other, "public").Datasets[0].Versions) != 1 {
		t.Fatal("removing a public version restored private data or affected another release")
	}
}
