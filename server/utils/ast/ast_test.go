package ast

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io"
	"path/filepath"
	"testing"
)

func TestAst(t *testing.T) {
	filename := filepath.Join("testdata", "plugin", "gva", "plugin.go")
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, filename, nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	if err := ast.Fprint(io.Discard, fileSet, file, nil); err != nil {
		t.Fatal(err)
	}
	if err := printer.Fprint(io.Discard, fileSet, file); err != nil {
		t.Fatal(err)
	}
}
