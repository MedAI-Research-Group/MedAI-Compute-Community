package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/datasetlibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
)

func TestDatasetInPlacePublicVersion(t *testing.T) {
	f := newFileFixture(t)
	owner, member := f.memberLogin(t)(1)
	root := t.TempDir()
	t.Setenv("EVAL_DATASETS_ROOT", root)
	public := filepath.Join(root, collectionDirectory, "public")
	const name = "original-study"
	source := filepath.Join(public, name)
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(source, "notes.txt")
	if err := os.WriteFile(file, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}

	// This instance predates registration and must retain its literal target.
	old := model.Instance{UserId: ptr(int64(owner)), ContainerStatus: ptr("exited"), MountedDatasets: []string{"public:" + name}}
	if err := filemanager.WithDatasetDirectories(owner, false, old.MountedDatasets, func(m []model.DatasetMount) error {
		old.DatasetMounts = m
		return f.db.Create(&old).Error
	}); err != nil {
		t.Fatal(err)
	}
	d := model.Dataset{Name: "Study", Visibility: model.DatasetPublic, LastNumber: 1}
	if err := f.db.Create(&d).Error; err != nil {
		t.Fatal(err)
	}
	v := model.DatasetVersion{ID: 42, DatasetID: d.ID, Number: 1, Visibility: d.Visibility, InPlacePath: name, FileCount: 1, Size: original.Size(), InPlaceDiskBytes: 1 << 25}
	if err := f.db.Create(&v).Error; err != nil {
		t.Fatal(err)
	}
	const endpoint = "/instance/datasetLibrary"
	var library datasetlibrary.Library
	res := f.call("GET", endpoint+"?visibility=public", member, "", nil, nil)
	expectFileResponse(t, res, 0, &library)
	if len(library.Datasets) != 1 || len(library.Datasets[0].Versions) != 1 || strings.Contains(res.Body.String(), name) || strings.Contains(res.Body.String(), root) {
		t.Fatalf("unexpected in-place listing: %s", res.Body.String())
	}
	listed := library.Datasets[0].Versions[0]
	if len(listed.Mounts) != 1 || listed.Mounts[0].ID != old.ID || library.Quota.Used < v.InPlaceDiskBytes {
		t.Fatalf("lost legacy mount or registered footprint: %+v, %+v", listed.Mounts, library.Quota)
	}
	if !listed.InPlace || listed.Reference != "public:@v/42" || listed.Target != v.Target() {
		t.Fatalf("unexpected version: %+v", listed)
	}
	if err := filemanager.WithStoredDatasetDirectories(owner, false, old.MountedDatasets, old.DatasetMounts, func(m []model.DatasetMount) error {
		if !slices.Equal(m, old.DatasetMounts) || len(m) != 1 || m[0].Source != source || m[0].Target != "/datasets/public/"+name || m[0].Version != "" {
			t.Fatalf("changed existing binding: %+v", m)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := filemanager.WithDatasetDirectories(owner, false, []string{listed.Reference}, func(m []model.DatasetMount) error {
		want := model.DatasetMount{Reference: listed.Reference, Visibility: d.Visibility, Source: source, Target: v.Target(), Version: "v1"}
		if len(m) != 1 || m[0] != want {
			t.Fatalf("unexpected version binding: %+v", m)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	for _, id := range []uint{v.ID, 0} {
		route := fmt.Sprintf("/instance/datasetImpact?datasetId=%d&versionId=%d", d.ID, id)
		expectFileResponse(t, f.call("GET", route, f.admin, "", nil, nil), 7, nil)
		expectFileResponse(t, f.json("DELETE", endpoint, f.admin, map[string]any{"datasetId": d.ID, "versionId": id, "confirmation": "forced"}), 7, nil)
	}
	expectFileResponse(t, f.json("DELETE", datasetScopeFiles("delete", "public", ""), f.admin, map[string]string{"path": name + "/notes.txt"}), 7, nil)
	raw := datasetScopeFiles("raw", "public", "notes.txt") + fmt.Sprintf("&versionId=%d", v.ID)
	if got := f.call("GET", raw, member, "", nil, nil).Body.String(); got != "sample" {
		t.Fatalf("unexpected version preview: %q", got)
	}
	if current, err := os.Stat(file); err != nil || !os.SameFile(original, current) {
		t.Fatalf("original file missing or replaced: %v", err)
	}

	// Use existing directories so missing storage cannot mask an invalid mapping.
	private := filepath.Join(root, collectionDirectory, "private", fmt.Sprint(owner), name)
	if err := os.MkdirAll(private, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(private, filepath.Join(public, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(source, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	privateDataset := model.Dataset{Name: "Private study", Visibility: model.DatasetPrivate, OwnerID: owner}
	if err := f.db.Create(&privateDataset).Error; err != nil {
		t.Fatal(err)
	}
	viewer := datasetlibrary.Viewer{ID: owner}
	for i, tc := range []struct {
		visibility model.DatasetVisibility
		owner      uint
		path       string
	}{
		{model.DatasetPublic, 0, "../private/" + fmt.Sprint(owner) + "/" + name},
		{model.DatasetPublic, 0, source},
		{model.DatasetPublic, 0, "escape"},
		{model.DatasetPublic, 0, name + "/nested"},
		{model.DatasetPrivate, owner, name},
	} {
		bad := model.DatasetVersion{ID: uint(100 + i), DatasetID: d.ID, Number: uint(2 + i), Visibility: tc.visibility, OwnerID: tc.owner, InPlacePath: tc.path}
		if tc.visibility == model.DatasetPrivate {
			bad.DatasetID = privateDataset.ID
		}
		if err := f.db.Create(&bad).Error; err != nil {
			t.Fatal(err)
		}
		if scope, _, err := viewer.Open(t.Context(), tc.visibility, bad.ID, 0); err == nil {
			scope.Close()
			t.Fatalf("opened invalid %s mapping %q", tc.visibility, tc.path)
		}
		if err := filemanager.WithDatasetDirectories(owner, false, []string{bad.Reference()}, func([]model.DatasetMount) error {
			t.Fatalf("mounted invalid %s mapping %q", tc.visibility, tc.path)
			return nil
		}); err == nil {
			t.Fatalf("accepted invalid mapping %q", tc.path)
		}
	}
}
