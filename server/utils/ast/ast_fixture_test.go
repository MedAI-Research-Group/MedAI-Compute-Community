package ast

import (
	"go/ast"
	"os"
	"path/filepath"
	"testing"
)

func copyASTFixture(t *testing.T, source string) string {
	t.Helper()
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatalf("read fixture %s: %v", source, err)
	}
	path := filepath.Join(t.TempDir(), filepath.Base(source))
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatalf("copy fixture %s: %v", source, err)
	}
	return path
}

func applyASTEdit(t *testing.T, a Ast, path string, edit func(*ast.File) error) {
	t.Helper()
	file, err := a.Parse(path, nil)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	if err := edit(file); err != nil {
		t.Fatalf("edit fixture: %v", err)
	}
	if err := a.Format(path, nil, file); err != nil {
		t.Fatalf("format fixture: %v", err)
	}
	if _, err := a.Parse(path, nil); err != nil {
		t.Fatalf("parse edited fixture: %v", err)
	}
}
