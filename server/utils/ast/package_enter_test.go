package ast

import (
	"path/filepath"
	"testing"
)

func TestPackageEnter_Rollback(t *testing.T) {
	type fields struct {
		Type              Type
		Path              string
		ImportPath        string
		StructName        string
		PackageName       string
		PackageStructName string
	}
	tests := []struct {
		name   string
		fields fields
	}{
		{
			name: "测试ExampleApiGroup回滚",
			fields: fields{
				Type:              TypePackageApiEnter,
				Path:              filepath.Join("..", "..", "api", "v1", "enter.go"),
				ImportPath:        `"github.com/flipped-aurora/gin-vue-admin/server/api/v1/example"`,
				StructName:        "ExampleApiGroup",
				PackageName:       "example",
				PackageStructName: "ApiGroup",
			},
		},
		{
			name: "测试ExampleRouterGroup回滚",
			fields: fields{
				Type:              TypePackageRouterEnter,
				Path:              filepath.Join("..", "..", "router", "enter.go"),
				ImportPath:        `"github.com/flipped-aurora/gin-vue-admin/server/router/example"`,
				StructName:        "Example",
				PackageName:       "example",
				PackageStructName: "RouterGroup",
			},
		},
		{
			name: "测试ExampleServiceGroup回滚",
			fields: fields{
				Type:              TypePackageServiceEnter,
				Path:              filepath.Join("..", "..", "service", "enter.go"),
				ImportPath:        `"github.com/flipped-aurora/gin-vue-admin/server/service/example"`,
				StructName:        "ExampleServiceGroup",
				PackageName:       "example",
				PackageStructName: "ServiceGroup",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &PackageEnter{
				Type:              tt.fields.Type,
				Path:              copyASTFixture(t, tt.fields.Path),
				ImportPath:        tt.fields.ImportPath,
				StructName:        tt.fields.StructName,
				PackageName:       tt.fields.PackageName,
				PackageStructName: tt.fields.PackageStructName,
			}
			applyASTEdit(t, a, a.Path, a.Rollback)
		})
	}
}

func TestPackageEnter_Injection(t *testing.T) {
	type fields struct {
		Type              Type
		Path              string
		ImportPath        string
		StructName        string
		PackageName       string
		PackageStructName string
	}
	tests := []struct {
		name   string
		fields fields
	}{
		{
			name: "测试ExampleApiGroup注入",
			fields: fields{
				Type:              TypePackageApiEnter,
				Path:              filepath.Join("..", "..", "api", "v1", "enter.go"),
				ImportPath:        `"github.com/flipped-aurora/gin-vue-admin/server/api/v1/example"`,
				StructName:        "ExampleApiGroup",
				PackageName:       "example",
				PackageStructName: "ApiGroup",
			},
		},
		{
			name: "测试ExampleRouterGroup注入",
			fields: fields{
				Type:              TypePackageRouterEnter,
				Path:              filepath.Join("..", "..", "router", "enter.go"),
				ImportPath:        `"github.com/flipped-aurora/gin-vue-admin/server/router/example"`,
				StructName:        "Example",
				PackageName:       "example",
				PackageStructName: "RouterGroup",
			},
		},
		{
			name: "测试ExampleServiceGroup注入",
			fields: fields{
				Type:              TypePackageServiceEnter,
				Path:              filepath.Join("..", "..", "service", "enter.go"),
				ImportPath:        `"github.com/flipped-aurora/gin-vue-admin/server/service/example"`,
				StructName:        "ExampleServiceGroup",
				PackageName:       "example",
				PackageStructName: "ServiceGroup",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &PackageEnter{
				Type:              tt.fields.Type,
				Path:              copyASTFixture(t, tt.fields.Path),
				ImportPath:        tt.fields.ImportPath,
				StructName:        tt.fields.StructName,
				PackageName:       tt.fields.PackageName,
				PackageStructName: tt.fields.PackageStructName,
			}
			applyASTEdit(t, a, a.Path, a.Injection)
		})
	}
}
