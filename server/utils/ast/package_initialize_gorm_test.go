package ast

import (
	"path/filepath"
	"testing"
)

func TestPackageInitializeGorm_Injection(t *testing.T) {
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
			name: "测试 &example.ExaFileUploadAndDownload{} 注入",
			fields: fields{
				Type:        TypePackageInitializeGorm,
				Path:        filepath.Join("testdata", "package", "initialize", "gorm_biz.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/model/example"`,
				StructName:  "ExaFileUploadAndDownload",
				PackageName: "example",
				IsNew:       false,
			},
		},
		{
			name: "测试 &example.ExaCustomer{} 注入",
			fields: fields{
				Type:        TypePackageInitializeGorm,
				Path:        filepath.Join("testdata", "package", "initialize", "gorm_biz.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/model/example"`,
				StructName:  "ExaCustomer",
				PackageName: "example",
				IsNew:       false,
			},
		},
		{
			name: "测试 new(example.ExaFileUploadAndDownload) 注入",
			fields: fields{
				Type:        TypePackageInitializeGorm,
				Path:        filepath.Join("testdata", "package", "initialize", "gorm_biz.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/model/example"`,
				StructName:  "ExaFileUploadAndDownload",
				PackageName: "example",
				IsNew:       true,
			},
		},
		{
			name: "测试 new(example.ExaCustomer) 注入",
			fields: fields{
				Type:        TypePackageInitializeGorm,
				Path:        filepath.Join("testdata", "package", "initialize", "gorm_biz.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/model/example"`,
				StructName:  "ExaCustomer",
				PackageName: "example",
				IsNew:       true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &PackageInitializeGorm{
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

func TestPackageInitializeGorm_Rollback(t *testing.T) {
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
			name: "测试 &example.ExaFileUploadAndDownload{} 回滚",
			fields: fields{
				Type:        TypePackageInitializeGorm,
				Path:        filepath.Join("testdata", "package", "initialize", "gorm_biz.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/model/example"`,
				StructName:  "ExaFileUploadAndDownload",
				PackageName: "example",
				IsNew:       false,
			},
		},
		{
			name: "测试 &example.ExaCustomer{} 回滚",
			fields: fields{
				Type:        TypePackageInitializeGorm,
				Path:        filepath.Join("testdata", "package", "initialize", "gorm_biz.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/model/example"`,
				StructName:  "ExaCustomer",
				PackageName: "example",
				IsNew:       false,
			},
		},
		{
			name: "测试 new(example.ExaFileUploadAndDownload) 回滚",
			fields: fields{
				Type:        TypePackageInitializeGorm,
				Path:        filepath.Join("testdata", "package", "initialize", "gorm_biz.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/model/example"`,
				StructName:  "ExaFileUploadAndDownload",
				PackageName: "example",
				IsNew:       true,
			},
		},
		{
			name: "测试 new(example.ExaCustomer) 回滚",
			fields: fields{
				Type:        TypePackageInitializeGorm,
				Path:        filepath.Join("testdata", "package", "initialize", "gorm_biz.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/model/example"`,
				StructName:  "ExaCustomer",
				PackageName: "example",
				IsNew:       true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &PackageInitializeGorm{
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
