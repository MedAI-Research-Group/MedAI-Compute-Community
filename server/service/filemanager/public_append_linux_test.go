package filemanager

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

func TestPublicAppendRecovery(t *testing.T) {
	t.Setenv("EVAL_DATASETS_ROOT", t.TempDir())
	s, err := OpenDatasets(instance.DatasetPublic, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := filepath.Join(s.LibraryRoot(), "registered")
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	v := instance.DatasetVersion{ID: 1, Visibility: instance.DatasetPublic, InPlacePath: "registered"}
	dst, err := s.PublicAppendRoot(v, "")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	outside := t.TempDir()
	if err = os.Symlink(outside, filepath.Join(dir, "redirect")); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "original"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	payload, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer payload.Close()
	files := []TransferFile{{Path: "first", Size: 3}, {Path: "sub/second", Size: 3}}
	if err = payload.Mkdir("sub", 0700); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if err = payload.WriteFile(f.Path, []byte("new"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"original", "original/child", "redirect/child", "../outside"} {
		if _, err = dst.LinkPublicAppend(t.Context(), payload, []TransferFile{files[0], {Path: bad, Size: 3}}); err == nil {
			t.Fatal("unsafe destination", bad)
		}
		if _, err = os.Stat(filepath.Join(dir, "first")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("preflight exposed a partial batch", err)
		}
	}
	if _, err = dst.LinkPublicAppend(t.Context(), payload, files[:1]); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = dst.LinkPublicAppend(t.Context(), payload, files); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		first, err := payload.Stat(f.Path)
		if err != nil {
			t.Fatal(err)
		}
		second, err := os.Stat(filepath.Join(dir, f.Path))
		if err != nil || !os.SameFile(first, second) {
			t.Fatal("wrong recovery file", err)
		}
	}
	if err = dst.CheckPublicAppend(t.Context(), files, nil); err == nil {
		t.Fatal("a separate task could replace delivered files")
	}
}
