package filemanager

import (
	"errors"
	"io/fs"
	"os"
	"testing"
)

func TestMountLinks(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	both := MountLinks{Datasets: true, Models: true}
	if !errors.Is(s.EnsureMountLinks(both), ErrRestricted) {
		t.Fatal("expected a verified personal workspace")
	}
	s.runtimeID = 1000001
	check := func(name, target string) {
		t.Helper()
		if got, err := s.root.Readlink(name); err != nil || got != target {
			t.Fatalf("%s -> %q, %v", name, got, err)
		}
	}
	if err := s.root.Mkdir("datasets", 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.root.Symlink("/custom/missing", "models"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.EnsureMountLinks(both); err != nil {
			t.Fatal(err)
		}
		check("datasets-mounted", "/datasets")
		check("models-mounted", "/models")
		check("models", "/custom/missing")
	}
	if err := s.PruneIdleMountLinks(MountLinks{Models: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.root.Lstat("datasets-mounted"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("old dataset shortcut remained")
	}
	check("models-mounted", "/models")
	check("models", "/custom/missing")
	if err := s.root.WriteFile("datasets-mounted", []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneIdleMountLinks(MountLinks{}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.EnsureMountLinks(both), ErrConflict) {
		t.Fatal("should report both names occupied")
	}
	check("models-mounted", "/models")
	if got, err := os.ReadFile(dir + "/datasets-mounted"); err != nil || string(got) != "keep" {
		t.Fatal("overwrote a file")
	}
	if info, err := s.root.Lstat("datasets"); err != nil || !info.IsDir() {
		t.Fatal("overwrote a directory")
	}
}
