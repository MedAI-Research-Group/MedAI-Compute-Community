package ast

import (
	"path/filepath"
	"testing"
)

func pluginInitializeFixture(t *testing.T) *PluginInitializeV2 {
	t.Helper()
	return &PluginInitializeV2{
		Type:        TypePluginInitializeV2,
		Path:        copyASTFixture(t, filepath.Join("..", "..", "initialize", "plugin_biz_v2.go")),
		PluginPath:  filepath.Join("testdata", "plugin", "gva", "plugin.go"),
		ImportPath:  `"github.com/flipped-aurora/gin-vue-admin/server/plugin/gva"`,
		PackageName: "gva",
	}
}

func TestPluginInitialize_Injection(t *testing.T) {
	a := pluginInitializeFixture(t)
	applyASTEdit(t, a, a.Path, a.Injection)
}

func TestPluginInitialize_Rollback(t *testing.T) {
	a := pluginInitializeFixture(t)
	applyASTEdit(t, a, a.Path, a.Injection)
	applyASTEdit(t, a, a.Path, a.Rollback)
}
