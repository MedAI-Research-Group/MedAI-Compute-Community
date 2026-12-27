package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
)

func TestDatasetVersionBindings(t *testing.T) {
	f := newFileFixture(t)
	owner, token := f.memberLogin(t)(1)
	if _, err := utils.GetCasbin().AddPolicy("888", "/instance/findInstance", "GET"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	t.Setenv("EVAL_DATASETS_ROOT", root)
	private := filepath.Join(root, collectionDirectory, "private", fmt.Sprint(owner))
	public := filepath.Join(root, collectionDirectory, "public")
	for _, dir := range []string{filepath.Join(private, ".medai-versions/123"), filepath.Join(public, ".medai-versions/42"), filepath.Join(public, "study"), filepath.Join(private, "@v/123")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range []model.DatasetVersion{
		{ID: 123, DatasetID: 21, Number: 3, Visibility: model.DatasetPrivate, OwnerID: owner},
		{ID: 42, DatasetID: 15, Number: 1, Visibility: model.DatasetPublic},
	} {
		if err := f.db.Create(&v).Error; err != nil {
			t.Fatal(err)
		}
	}
	refs := []string{"private:@v/123", "public:@v/42", "public:study"}
	// A matching on-disk directory alone must not authorize another account,
	// a deleted version, an alternate visibility or a raw storage path.
	for _, dir := range []string{
		filepath.Join(root, collectionDirectory, "private", fmt.Sprint(owner+1), ".medai-versions/123"),
		filepath.Join(public, ".medai-versions/123"),
		filepath.Join(private, ".medai-versions/456"),
	} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		user uint
		ref  string
	}{
		{owner + 1, refs[0]}, {owner, "public:@v/123"}, {owner, "private:@v/456"},
		{owner, "private:.medai-versions"}, {owner, "private:.medai-versions/123"},
		{owner, "private:./@v/123"}, {owner, "private:@v/0123"}, {owner, "private:."},
	} {
		if err := filemanager.WithDatasetDirectories(tc.user, false, []string{tc.ref}, func([]model.DatasetMount) error {
			t.Fatalf("accepted invalid reference %q", tc.ref)
			return nil
		}); err == nil {
			t.Fatalf("expected denial for %q", tc.ref)
		}
	}
	legacy := []model.DatasetMount{{Reference: refs[0], Visibility: model.DatasetPrivate, Source: filepath.Join(private, "@v/123"), Target: "/datasets/private/@v/123"}}
	if err := filemanager.WithStoredDatasetDirectories(owner, false, refs[:1], legacy, func(m []model.DatasetMount) error {
		if !slices.Equal(m, legacy) {
			t.Fatalf("reinterpreted an old directory as a version: %+v", m)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	inst := model.Instance{UserId: ptr(int64(owner)), ContainerStatus: ptr("exited"), MountedDatasets: refs}
	if err := filemanager.WithDatasetDirectories(owner, false, refs, func(m []model.DatasetMount) error {
		if len(m) != 3 || m[0].Source != filepath.Join(private, ".medai-versions/123") || m[1].Source != filepath.Join(public, ".medai-versions/42") {
			t.Fatalf("unexpected version sources: %+v", m)
		}
		inst.DatasetMounts = m
		return f.db.Create(&inst).Error
	}); err != nil {
		t.Fatal(err)
	}
	for _, viewer := range []string{token, f.admin} {
		res := f.call("GET", fmt.Sprintf("/instance/findInstance?ID=%d", inst.ID), viewer, "", nil, nil)
		var data struct {
			DatasetBindings []struct{ Reference, Target, Version string }
		}
		expectFileResponse(t, res, 0, &data)
		b := data.DatasetBindings
		if strings.Contains(res.Body.String(), root) || len(b) < 2 || b[len(b)-2].Target != "/datasets/public/15/v1" || b[len(b)-2].Version != "v1" || b[len(b)-1].Version != "" {
			t.Fatalf("incorrect public or legacy bindings: %s", res.Body.String())
		}
		if viewer == token {
			if len(b) != 3 || b[0].Reference != refs[0] || b[0].Target != "/datasets/private/21/v3" || b[0].Version != "v3" {
				t.Fatalf("incorrect owner bindings: %+v", b)
			}
		} else if len(b) != 2 || strings.Contains(res.Body.String(), "private:@v") || strings.Contains(res.Body.String(), "/datasets/private/") {
			t.Fatal("private binding visible to non-owner")
		}
	}
	if err := f.db.Delete(&model.DatasetVersion{}, 123).Error; err != nil {
		t.Fatal(err)
	}
	if err := filemanager.WithStoredDatasetDirectories(owner, false, refs, inst.DatasetMounts, func([]model.DatasetMount) error {
		t.Fatal("replaced missing version with same-named legacy directory")
		return nil
	}); err == nil {
		t.Fatal("expected missing version to block activation")
	}
}
