package ast

import (
	"path/filepath"
	"testing"
)

func TestPluginGenModel_Injection(t *testing.T) {
	type fields struct {
		Type        Type
		Path        string
		ImportPath  string
		PackageName string
		StructName  string
		IsNew       bool
	}
	tests := []struct {
		name   string
		fields fields
	}{
		{
			name: "测试 GvaUser 结构体注入",
			fields: fields{
				Type:        TypePluginGen,
				Path:        filepath.Join("testdata", "plugin", "gva", "gen", "main.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/model"`,
				PackageName: "model",
				StructName:  "User",
				IsNew:       false,
			},
		},
		{
			name: "测试 GvaUser 结构体注入",
			fields: fields{
				Type:        TypePluginGen,
				Path:        filepath.Join("testdata", "plugin", "gva", "gen", "main.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/model"`,
				PackageName: "model",
				StructName:  "User",
				IsNew:       true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &PluginGen{
				Type:        tt.fields.Type,
				Path:        copyASTFixture(t, tt.fields.Path),
				ImportPath:  tt.fields.ImportPath,
				PackageName: tt.fields.PackageName,
				StructName:  tt.fields.StructName,
				IsNew:       tt.fields.IsNew,
			}
			applyASTEdit(t, a, a.Path, a.Injection)
		})
	}
}

func TestPluginGenModel_Rollback(t *testing.T) {
	type fields struct {
		Type        Type
		Path        string
		ImportPath  string
		PackageName string
		StructName  string
		IsNew       bool
	}
	tests := []struct {
		name   string
		fields fields
	}{
		{
			name: "测试 GvaUser 回滚",
			fields: fields{
				Type:        TypePluginGen,
				Path:        filepath.Join("testdata", "plugin", "gva", "gen", "main.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/model"`,
				PackageName: "model",
				StructName:  "User",
				IsNew:       false,
			},
		},
		{
			name: "测试 GvaUser 回滚",
			fields: fields{
				Type:        TypePluginGen,
				Path:        filepath.Join("testdata", "plugin", "gva", "gen", "main.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/model"`,
				PackageName: "model",
				StructName:  "User",
				IsNew:       true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &PluginGen{
				Type:        tt.fields.Type,
				Path:        copyASTFixture(t, tt.fields.Path),
				ImportPath:  tt.fields.ImportPath,
				PackageName: tt.fields.PackageName,
				StructName:  tt.fields.StructName,
				IsNew:       tt.fields.IsNew,
			}
			applyASTEdit(t, a, a.Path, a.Injection)
			applyASTEdit(t, a, a.Path, a.Rollback)
		})
	}
}
