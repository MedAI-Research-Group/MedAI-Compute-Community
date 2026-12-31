package filemanager

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestPythonInventoryBoundaries(t *testing.T) {
	root := t.TempDir()
	pkg := filepath.Join(root, ".venv/lib/python3.11/site-packages/demo-1.0.dist-info")
	if err := os.MkdirAll(pkg, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "METADATA"), []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(pkg, "METADATA"), filepath.Join(pkg, "dup")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(pkg, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, ".venv"), filepath.Join(root, "env")); err != nil {
		t.Fatal(err)
	}
	scope, err := OpenWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	got := scope.PythonInventory(context.Background())
	if got.Partial || got.Bytes != 3 || len(got.Distributions) != 1 {
		t.Fatal(got)
	}
}
