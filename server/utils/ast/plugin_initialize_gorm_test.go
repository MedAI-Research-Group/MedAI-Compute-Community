package ast

import (
	"path/filepath"
	"testing"
)

func TestPluginInitializeGorm_Injection(t *testing.T) {
	type fields struct {
		Type        Type
		Path        string
		ImportPath  string
		StructName  string
		PackageName string
		IsNew       bool
	}
	tests := []struct {
		name   string
		fields fields
	}{
		{
			name: "测试 &model.User{} 注入",
			fields: fields{
				Type:        TypePluginInitializeGorm,
				Path:        filepath.Join("testdata", "plugin", "gva", "initialize", "gorm.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/model"`,
				StructName:  "User",
				PackageName: "model",
				IsNew:       false,
			},
		},
		{
			name: "测试 new(model.ExaCustomer) 注入",
			fields: fields{
				Type:        TypePluginInitializeGorm,
				Path:        filepath.Join("testdata", "plugin", "gva", "initialize", "gorm.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/model"`,
				StructName:  "User",
				PackageName: "model",
				IsNew:       true,
			},
		},
		{
			name: "测试 new(model.SysUsers) 注入",
			fields: fields{
				Type:        TypePluginInitializeGorm,
				Path:        filepath.Join("testdata", "plugin", "gva", "initialize", "gorm.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/model"`,
				StructName:  "SysUser",
				PackageName: "model",
				IsNew:       true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &PluginInitializeGorm{
				Type:        tt.fields.Type,
				Path:        copyASTFixture(t, tt.fields.Path),
				ImportPath:  tt.fields.ImportPath,
				StructName:  tt.fields.StructName,
				PackageName: tt.fields.PackageName,
				IsNew:       tt.fields.IsNew,
			}
			applyASTEdit(t, a, a.Path, a.Injection)
		})
	}
}

func TestPluginInitializeGorm_Rollback(t *testing.T) {
	type fields struct {
		Type        Type
		Path        string
		ImportPath  string
		StructName  string
		PackageName string
		IsNew       bool
	}
	tests := []struct {
		name   string
		fields fields
	}{
		{
			name: "测试 &model.User{} 回滚",
			fields: fields{
				Type:        TypePluginInitializeGorm,
				Path:        filepath.Join("testdata", "plugin", "gva", "initialize", "gorm.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/model"`,
				StructName:  "User",
				PackageName: "model",
				IsNew:       false,
			},
		},
		{
			name: "测试 new(model.ExaCustomer) 回滚",
			fields: fields{
				Type:        TypePluginInitializeGorm,
				Path:        filepath.Join("testdata", "plugin", "gva", "initialize", "gorm.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/model"`,
				StructName:  "User",
				PackageName: "model",
				IsNew:       true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &PluginInitializeGorm{
				Type:        tt.fields.Type,
				Path:        copyASTFixture(t, tt.fields.Path),
				ImportPath:  tt.fields.ImportPath,
				StructName:  tt.fields.StructName,
				PackageName: tt.fields.PackageName,
				IsNew:       tt.fields.IsNew,
			}
			applyASTEdit(t, a, a.Path, a.Injection)
			applyASTEdit(t, a, a.Path, a.Rollback)
		})
	}
}
