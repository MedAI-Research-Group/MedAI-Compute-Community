package filemanager

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

func TestLiveMountChain(t *testing.T) {
	s, dir := versionFixture(t)
	ctx := t.Context()
	write := func(id uint, name string) []TransferFile {
		t.Helper()
		dest := filepath.Join(s.LibraryRoot(), DatasetVersionDirectory(id), name)
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, []byte("abc"), 0600); err != nil {
			t.Fatal(err)
		}
		f, err := s.VerifyDatasetVersion(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return []TransferFile{{Path: name, Size: 3, SHA256: f[0].SHA256}}
	}
	base := write(2, "a/x")
	view, err := s.PrepareLiveMount(ctx, DatasetVersionDirectory(2), 2, base)
	if err != nil {
		t.Fatal(err)
	}
	original, _ := os.Stat(filepath.Join(dir, "a/x"))
	visible, err := os.Stat(filepath.Join(view, "a/x"))
	if err != nil || !os.SameFile(original, visible) {
		t.Fatal("mount must not charge another copy", err)
	}
	before, err := os.Stat(view)
	if err != nil {
		t.Fatal(err)
	}
	m := instance.DatasetMount{Reference: "private:@v/2", Visibility: instance.DatasetPrivate, Source: view, Version: "v1"}
	mounts := []instance.DatasetMount{m, m}
	for _, step := range []struct {
		from, to uint
		name     string
	}{{2, 4, "b/new"}, {4, 6, "b/nested/next"}} {
		files := write(step.to, step.name)
		for range 2 {
			if err := s.SyncLiveMounts(ctx, DatasetVersionDirectory(step.to), step.from, step.to, files, mounts); err != nil {
				t.Fatal(err)
			}
		}
		if b, err := os.ReadFile(filepath.Join(view, step.name)); err != nil || string(b) != "abc" {
			t.Fatal("missing append", err)
		}
		if _, err := os.Stat(filepath.Join(dir, step.name)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("catalog was modified")
		}
	}
	if ids, err := LiveVersions(7, m, false); err != nil || !slices.Equal(ids, []uint{4, 6}) {
		t.Fatal(ids, err)
	}
	if ids, err := LiveVersions(8, m, false); err != nil || len(ids) != 0 {
		t.Fatal("cross-owner lookup", ids, err)
	}
	other := write(8, "unrelated")
	if err = s.SyncLiveMounts(ctx, DatasetVersionDirectory(8), 2, 8, other, mounts); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(view, "unrelated")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("followed another branch")
	}
	conflict := write(10, "a/x")
	if err = s.SyncLiveMounts(ctx, DatasetVersionDirectory(10), 6, 10, conflict, mounts); !errors.Is(err, ErrTransferContent) {
		t.Fatal("replaced original", err)
	}
	again, err := s.PrepareLiveMount(ctx, DatasetVersionDirectory(2), 2, base)
	if err != nil || again != view {
		t.Fatal("second mount changed source", err)
	}
	if after, err := os.Stat(view); err != nil || !os.SameFile(before, after) {
		t.Fatal("bind root replaced", err)
	}
	if f, err := s.VerifyDatasetVersion(ctx, 2); err != nil || len(f) != 1 {
		t.Fatal("original did not validate", err)
	}
	if err = os.Link(filepath.Join(dir, "a/x"), filepath.Join(filepath.Dir(dir), "unauthorized")); err != nil {
		t.Fatal(err)
	}
	if _, err = s.VerifyDatasetVersion(ctx, 2); err == nil {
		t.Fatal("unmanaged hard link accepted")
	}
	if err = s.RemoveDatasetVersion(2); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(view); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("retired view remains")
	}
}
