package ast

import (
	"path/filepath"
	"testing"
)

func TestPluginInitializeRouter_Injection(t *testing.T) {
	type fields struct {
		Type                 Type
		Path                 string
		ImportPath           string
		AppName              string
		GroupName            string
		PackageName          string
		FunctionName         string
		LeftRouterGroupName  string
		RightRouterGroupName string
	}
	tests := []struct {
		name   string
		fields fields
	}{
		{
			name: "测试 Gva插件User 注入",
			fields: fields{
				Type:                 TypePluginInitializeRouter,
				Path:                 filepath.Join("testdata", "plugin", "gva", "initialize", "router.go"),
				ImportPath:           `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/router"`,
				AppName:              "Router",
				GroupName:            "User",
				PackageName:          "router",
				FunctionName:         "Init",
				LeftRouterGroupName:  "public",
				RightRouterGroupName: "private",
			},
		},
		{
			name: "测试 中文 注入",
			fields: fields{
				Type:                 TypePluginInitializeRouter,
				Path:                 filepath.Join("testdata", "plugin", "gva", "initialize", "router.go"),
				ImportPath:           `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/router"`,
				AppName:              "Router",
				GroupName:            "U中文",
				PackageName:          "router",
				FunctionName:         "Init",
				LeftRouterGroupName:  "public",
				RightRouterGroupName: "private",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &PluginInitializeRouter{
				Type:                 tt.fields.Type,
				Path:                 copyASTFixture(t, tt.fields.Path),
				ImportPath:           tt.fields.ImportPath,
				AppName:              tt.fields.AppName,
				GroupName:            tt.fields.GroupName,
				PackageName:          tt.fields.PackageName,
				FunctionName:         tt.fields.FunctionName,
				LeftRouterGroupName:  tt.fields.LeftRouterGroupName,
				RightRouterGroupName: tt.fields.RightRouterGroupName,
			}
			applyASTEdit(t, a, a.Path, a.Injection)
		})
	}
}

func TestPluginInitializeRouter_Rollback(t *testing.T) {
	type fields struct {
		Type                 Type
		Path                 string
		ImportPath           string
		AppName              string
		GroupName            string
		PackageName          string
		FunctionName         string
		LeftRouterGroupName  string
		RightRouterGroupName string
	}
	tests := []struct {
		name   string
		fields fields
	}{
		{
			name: "测试 Gva插件User 回滚",
			fields: fields{
				Type:                 TypePluginInitializeRouter,
				Path:                 filepath.Join("testdata", "plugin", "gva", "initialize", "router.go"),
				ImportPath:           `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/router"`,
				AppName:              "Router",
				GroupName:            "User",
				PackageName:          "router",
				FunctionName:         "Init",
				LeftRouterGroupName:  "public",
				RightRouterGroupName: "private",
			},
		},
		{
			name: "测试 中文 注入",
			fields: fields{
				Type:                 TypePluginInitializeRouter,
				Path:                 filepath.Join("testdata", "plugin", "gva", "initialize", "router.go"),
				ImportPath:           `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva/router"`,
				AppName:              "Router",
				GroupName:            "U中文",
				PackageName:          "router",
				FunctionName:         "Init",
				LeftRouterGroupName:  "public",
				RightRouterGroupName: "private",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &PluginInitializeRouter{
				Type:                 tt.fields.Type,
				Path:                 copyASTFixture(t, tt.fields.Path),
				ImportPath:           tt.fields.ImportPath,
				AppName:              tt.fields.AppName,
				GroupName:            tt.fields.GroupName,
				PackageName:          tt.fields.PackageName,
				FunctionName:         tt.fields.FunctionName,
				LeftRouterGroupName:  tt.fields.LeftRouterGroupName,
				RightRouterGroupName: tt.fields.RightRouterGroupName,
			}
			applyASTEdit(t, a, a.Path, a.Injection)
			applyASTEdit(t, a, a.Path, a.Rollback)
		})
	}
}
