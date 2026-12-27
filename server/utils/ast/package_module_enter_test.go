package ast

import (
	"path/filepath"
	"testing"
)

func TestPackageModuleEnter_Rollback(t *testing.T) {
	type fields struct {
		Type        Type
		Path        string
		ImportPath  string
		StructName  string
		AppName     string
		GroupName   string
		ModuleName  string
		PackageName string
		ServiceName string
	}
	tests := []struct {
		name   string
		fields fields
	}{
		{
			name: "测试 FileUploadAndDownloadRouter 回滚",
			fields: fields{
				Type:        TypePackageRouterModuleEnter,
				Path:        filepath.Join("..", "..", "router", "example", "enter.go"),
				ImportPath:  `api "github.com/flipped-aurora/gin-vue-admin/server/api/v1"`,
				StructName:  "FileUploadAndDownloadRouter",
				AppName:     "ApiGroupApp",
				GroupName:   "ExampleApiGroup",
				ModuleName:  "exaFileUploadAndDownloadApi",
				PackageName: "api",
				ServiceName: "FileUploadAndDownloadApi",
			},
		},
		{
			name: "测试 FileUploadAndDownloadApi 回滚",
			fields: fields{
				Type:        TypePackageApiModuleEnter,
				Path:        filepath.Join("..", "..", "api", "v1", "example", "enter.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/service"`,
				StructName:  "FileUploadAndDownloadApi",
				AppName:     "ServiceGroupApp",
				GroupName:   "ExampleServiceGroup",
				ModuleName:  "fileUploadAndDownloadService",
				PackageName: "service",
				ServiceName: "FileUploadAndDownloadService",
			},
		},
		{
			name: "测试 FileUploadAndDownloadService 回滚",
			fields: fields{
				Type:        TypePackageServiceModuleEnter,
				Path:        filepath.Join("..", "..", "service", "example", "enter.go"),
				ImportPath:  ``,
				StructName:  "FileUploadAndDownloadService",
				AppName:     "",
				GroupName:   "",
				ModuleName:  "",
				PackageName: "",
				ServiceName: "",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &PackageModuleEnter{
				Type:        tt.fields.Type,
				Path:        copyASTFixture(t, tt.fields.Path),
				ImportPath:  tt.fields.ImportPath,
				StructName:  tt.fields.StructName,
				AppName:     tt.fields.AppName,
				GroupName:   tt.fields.GroupName,
				ModuleName:  tt.fields.ModuleName,
				PackageName: tt.fields.PackageName,
				ServiceName: tt.fields.ServiceName,
			}
			applyASTEdit(t, a, a.Path, a.Rollback)
		})
	}
}

func TestPackageModuleEnter_Injection(t *testing.T) {
	type fields struct {
		Type        Type
		Path        string
		ImportPath  string
		StructName  string
		AppName     string
		GroupName   string
		ModuleName  string
		PackageName string
		ServiceName string
	}
	tests := []struct {
		name   string
		fields fields
	}{
		{
			name: "测试 FileUploadAndDownloadRouter 注入",
			fields: fields{
				Type:        TypePackageRouterModuleEnter,
				Path:        filepath.Join("..", "..", "router", "example", "enter.go"),
				ImportPath:  `api "github.com/flipped-aurora/gin-vue-admin/server/api/v1"`,
				StructName:  "FileUploadAndDownloadRouter",
				AppName:     "ApiGroupApp",
				GroupName:   "ExampleApiGroup",
				ModuleName:  "exaFileUploadAndDownloadApi",
				PackageName: "api",
				ServiceName: "FileUploadAndDownloadApi",
			},
		},
		{
			name: "测试 FileUploadAndDownloadApi 注入",
			fields: fields{
				Type:        TypePackageApiModuleEnter,
				Path:        filepath.Join("..", "..", "api", "v1", "example", "enter.go"),
				ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/service"`,
				StructName:  "FileUploadAndDownloadApi",
				AppName:     "ServiceGroupApp",
				GroupName:   "ExampleServiceGroup",
				ModuleName:  "fileUploadAndDownloadService",
				PackageName: "service",
				ServiceName: "FileUploadAndDownloadService",
			},
		},
		{
			name: "测试 FileUploadAndDownloadService 注入",
			fields: fields{
				Type:        TypePackageServiceModuleEnter,
				Path:        filepath.Join("..", "..", "service", "example", "enter.go"),
				ImportPath:  ``,
				StructName:  "FileUploadAndDownloadService",
				AppName:     "",
				GroupName:   "",
				ModuleName:  "",
				PackageName: "",
				ServiceName: "",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &PackageModuleEnter{
				Type:        tt.fields.Type,
				Path:        copyASTFixture(t, tt.fields.Path),
				ImportPath:  tt.fields.ImportPath,
				StructName:  tt.fields.StructName,
				AppName:     tt.fields.AppName,
				GroupName:   tt.fields.GroupName,
				ModuleName:  tt.fields.ModuleName,
				PackageName: tt.fields.PackageName,
				ServiceName: tt.fields.ServiceName,
			}
			applyASTEdit(t, a, a.Path, a.Rollback)
			applyASTEdit(t, a, a.Path, a.Injection)
		})
	}
}
