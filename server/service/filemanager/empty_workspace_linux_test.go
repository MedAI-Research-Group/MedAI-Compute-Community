package filemanager

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFailedProvisionOnlyRemovesEmptyWorkspace(t *testing.T) {
	root := t.TempDir()
	storage, err := OpenWorkspaceStorage(root)
	if err != nil {
		t.Fatal(err)
	}
	defer storage.Close()
	if err := storage.Create("new"); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "new", "checkpoint")
	if err := os.WriteFile(marker, []byte("saved"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := storage.RemoveEmpty("new"); err == nil {
		t.Fatal("removed nonempty directory")
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "saved" {
		t.Fatal("lost checkpoint", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := storage.RemoveEmpty("new"); err != nil {
		t.Fatal(err)
	}
}
