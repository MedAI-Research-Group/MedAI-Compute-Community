package ast

import (
	"path/filepath"
	"testing"
)

func TestPluginEnter_Injection(t *testing.T) {
	type fields struct {
		Type            Type
		Path            string
		ImportPath      string
		StructName      string
		StructCamelName string
		ModuleName      string
		GroupName       string
		PackageName     string
		ServiceName     string
	}
	tests := []struct {
		name   string
		fields fields
		repeat bool
	}{
		{
			name: "测试 Gva插件UserApi 注入",
			fields: fields{
				Type:            TypePluginApiEnter,
				Path:            filepath.Join("testdata", "plugin", "gva", "api", "enter.go"),
				ImportPath:      `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/service"`,
				StructName:      "User",
				StructCamelName: "user",
				ModuleName:      "serviceUser",
				GroupName:       "Service",
				PackageName:     "service",
				ServiceName:     "User",
			},
		},
		{
			name: "测试 Gva插件UserRouter 注入",
			fields: fields{
				Type:            TypePluginRouterEnter,
				Path:            filepath.Join("testdata", "plugin", "gva", "router", "enter.go"),
				ImportPath:      `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/api"`,
				StructName:      "User",
				StructCamelName: "user",
				ModuleName:      "userApi",
				GroupName:       "Api",
				PackageName:     "api",
				ServiceName:     "User",
			},
		},
		{
			name: "测试 Gva插件UserService 注入",
			fields: fields{
				Type:            TypePluginServiceEnter,
				Path:            filepath.Join("testdata", "plugin", "gva", "service", "enter.go"),
				ImportPath:      "",
				StructName:      "User",
				StructCamelName: "user",
				ModuleName:      "",
				GroupName:       "",
				PackageName:     "",
				ServiceName:     "",
			},
		},
		{
			name:   "测试 gva的User 重复注入",
			repeat: true,
			fields: fields{
				Type:            TypePluginServiceEnter,
				Path:            filepath.Join("testdata", "plugin", "gva", "service", "enter.go"),
				ImportPath:      "",
				StructName:      "User",
				StructCamelName: "user",
				ModuleName:      "",
				GroupName:       "",
				PackageName:     "",
				ServiceName:     "",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &PluginEnter{
				Type:            tt.fields.Type,
				Path:            copyASTFixture(t, tt.fields.Path),
				ImportPath:      tt.fields.ImportPath,
				StructName:      tt.fields.StructName,
				StructCamelName: tt.fields.StructCamelName,
				ModuleName:      tt.fields.ModuleName,
				GroupName:       tt.fields.GroupName,
				PackageName:     tt.fields.PackageName,
				ServiceName:     tt.fields.ServiceName,
			}
			applyASTEdit(t, a, a.Path, a.Injection)
			if tt.repeat {
				applyASTEdit(t, a, a.Path, a.Injection)
			}
		})
	}
}

func TestPluginEnter_Rollback(t *testing.T) {
	type fields struct {
		Type            Type
		Path            string
		ImportPath      string
		StructName      string
		StructCamelName string
		ModuleName      string
		GroupName       string
		PackageName     string
		ServiceName     string
	}
	tests := []struct {
		name   string
		fields fields
	}{
		{
			name: "测试 Gva插件UserRouter 回滚",
			fields: fields{
				Type:            TypePluginRouterEnter,
				Path:            filepath.Join("testdata", "plugin", "gva", "router", "enter.go"),
				ImportPath:      `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/api"`,
				StructName:      "User",
				StructCamelName: "user",
				ModuleName:      "userApi",
				GroupName:       "Api",
				PackageName:     "api",
				ServiceName:     "User",
			},
		},
		{
			name: "测试 Gva插件UserApi 回滚",
			fields: fields{
				Type:            TypePluginApiEnter,
				Path:            filepath.Join("testdata", "plugin", "gva", "api", "enter.go"),
				ImportPath:      `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/service"`,
				StructName:      "User",
				StructCamelName: "user",
				ModuleName:      "serviceUser",
				GroupName:       "Service",
				PackageName:     "service",
				ServiceName:     "User",
			},
		},
		{
			name: "测试 Gva插件UserService 回滚",
			fields: fields{
				Type:            TypePluginServiceEnter,
				Path:            filepath.Join("testdata", "plugin", "gva", "service", "enter.go"),
				ImportPath:      "",
				StructName:      "User",
				StructCamelName: "user",
				ModuleName:      "",
				GroupName:       "",
				PackageName:     "",
				ServiceName:     "",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &PluginEnter{
				Type:            tt.fields.Type,
				Path:            copyASTFixture(t, tt.fields.Path),
				ImportPath:      tt.fields.ImportPath,
				StructName:      tt.fields.StructName,
				StructCamelName: tt.fields.StructCamelName,
				ModuleName:      tt.fields.ModuleName,
				GroupName:       tt.fields.GroupName,
				PackageName:     tt.fields.PackageName,
				ServiceName:     tt.fields.ServiceName,
			}
			applyASTEdit(t, a, a.Path, a.Injection)
			applyASTEdit(t, a, a.Path, a.Rollback)
		})
	}
}
