package filemanager

import (
	"errors"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/google/uuid"
	"os"
	"path/filepath"
	"testing"
)

func TestStoredPublicProjectionFailsClosed(t *testing.T) {
	t.Setenv("EVAL_DATASETS_ROOT", t.TempDir())
	t.Setenv("MEDAI_DATASET_SSD", "0")
	s, err := OpenDatasets(instance.DatasetPublic, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.root.Mkdir("registered", 0700); err != nil {
		t.Fatal(err)
	}
	want, err := s.openPinned("registered")
	if err != nil {
		t.Fatal(err)
	}
	defer want.Close()
	if err := os.Symlink("registered", filepath.Join(s.LibraryRoot(), "link")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"registered", "link", ".", "../registered"} {
		if f, err := s.readOnlyProjection(name, want); err == nil {
			f.Close()
			t.Fatalf("accepted writable or indirect mount %q", name)
		}
	}
	v := instance.DatasetVersion{ID: 1, Visibility: instance.DatasetPublic, InPlacePath: "registered", Storage: "ssd"}
	if f, err := s.storedPublicProjection(v); err == nil {
		f.Close()
		t.Fatal("offline SSD fell through to old public directory")
	}
}

func TestStorageMove(t *testing.T) {
	src, dir := versionFixture(t)
	if err := os.WriteFile(filepath.Join(dir, "a/item"), []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	manifest, err := src.VerifyDatasetVersion(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := OpenDatasets(instance.DatasetPrivate, 8, true)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	v := instance.DatasetVersion{ID: 2, Size: 3, FileCount: 1, Manifest: manifest, StorageToken: uuid.NewString()}
	for _, cancel := range []bool{true, false} {
		v.StorageSource, v.StorageDest, err = dst.StageStorage(t.Context(), src, v)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = dst.OpenDatasetVersion(2); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("staging visible")
		}
		if err = dst.InstallStorage(src, v); err != nil {
			t.Fatal(err)
		}
		if cancel {
			if err = dst.ReclaimStorage(v, false); err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(filepath.Join(dir, "a/item")); err != nil || string(b) != "abc" {
				t.Fatal("lost original")
			}
		}
	}
	if err = src.ReclaimStorage(v, true); err != nil {
		t.Fatal(err)
	}
	if err = src.ReclaimStorage(v, true); err != nil {
		t.Fatal("cleanup not idempotent", err)
	}
	if _, err = os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("source retained")
	}
	if got, e := dst.VerifyDatasetVersion(t.Context(), 2); e != nil || len(got) != 1 || got[0] != manifest[0] {
		t.Fatal(got, e)
	}
}

func TestStorageCorruptVersion(t *testing.T) {
	src, dir := versionFixture(t)
	if err := os.WriteFile(filepath.Join(dir, "a/item"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	dst, err := OpenDatasets(instance.DatasetPrivate, 8, true)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	v := instance.DatasetVersion{ID: 2, Size: 3, FileCount: 1, Manifest: []instance.DatasetFile{{Path: "a/item", Size: 3, SHA256: "invalid"}}, StorageToken: uuid.NewString()}
	if _, _, err = dst.StageStorage(t.Context(), src, v); !errors.Is(err, ErrTransferContent) {
		t.Fatal(err)
	}
	if err = dst.ReclaimStorage(v, false); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDAI_DATASET_SSD", "0")
	if _, err = OpenDatasetStorage(instance.DatasetPrivate, 7, true, "ssd"); err == nil {
		t.Fatal("offline SSD fell through to HDD")
	}
}
