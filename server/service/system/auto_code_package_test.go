package system

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/config"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/utils/ast"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func setupAutoCodeTest(t *testing.T) (*gorm.DB, string) {
	t.Helper()
	root := t.TempDir()
	serverDir := filepath.Join(root, "server")
	if err := os.CopyFS(filepath.Join(serverDir, "resource"), os.DirFS(filepath.Join("..", "..", "resource"))); err != nil {
		t.Fatalf("copy code templates: %v", err)
	}

	db, err := gorm.Open(sqlite.Open(filepath.Join(root, "autocode.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get database connection: %v", err)
	}
	oldDB, oldConfig := global.GVA_DB, global.GVA_CONFIG.AutoCode
	t.Cleanup(func() {
		global.GVA_DB, global.GVA_CONFIG.AutoCode = oldDB, oldConfig
		if err := sqlDB.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	if err := db.AutoMigrate(&model.SysAutoCodePackage{}, &model.SysAutoCodeHistory{}); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}
	global.GVA_DB = db
	global.GVA_CONFIG.AutoCode = config.Autocode{
		Root:   root,
		Server: "server",
		Web:    "web",
		Module: "github.com/flipped-aurora/gin-vue-admin/server",
	}
	return db, serverDir
}

func Test_autoCodePackage_Create(t *testing.T) {
	for _, tt := range []struct {
		template, generatedFile, registrationFile, registration string
	}{
		{"package", "service/gva/enter.go", "service/enter.go", "GvaServiceGroup"},
		{"plugin", "plugin/gva/plugin.go", "initialize/plugin_biz_v2.go", "PluginInitV2(engine, gva.Plugin)"},
	} {
		t.Run(tt.template, func(t *testing.T) {
			db, serverDir := setupAutoCodeTest(t)
			registrationPath := filepath.Join(serverDir, tt.registrationFile)
			source, err := os.ReadFile(filepath.Join("..", "..", tt.registrationFile))
			if err != nil {
				t.Fatalf("read registration fixture: %v", err)
			}
			if err := os.MkdirAll(filepath.Dir(registrationPath), 0700); err != nil {
				t.Fatalf("create registration fixture directory: %v", err)
			}
			if err := os.WriteFile(registrationPath, source, 0600); err != nil {
				t.Fatalf("write registration fixture: %v", err)
			}

			s := &autoCodePackage{}
			info := &request.SysAutoCodePackageCreate{Template: tt.template, PackageName: "gva"}
			if err := s.Create(t.Context(), info); err != nil {
				t.Fatalf("Create: %v", err)
			}
			var created model.SysAutoCodePackage
			if err := db.Where("package_name = ? AND template = ?", info.PackageName, info.Template).First(&created).Error; err != nil {
				t.Errorf("read created package: %v", err)
			}
			if _, err := os.Stat(filepath.Join(serverDir, tt.generatedFile)); err != nil {
				t.Errorf("read generated file: %v", err)
			}
			registered, err := os.ReadFile(registrationPath)
			if err != nil {
				t.Fatalf("read updated registration: %v", err)
			}
			if !strings.Contains(string(registered), tt.registration) {
				t.Errorf("%s is missing registration %q", tt.registrationFile, tt.registration)
			}
		})
	}
}

func Test_autoCodePackage_templates(t *testing.T) {
	_, serverDir := setupAutoCodeTest(t)
	entity := model.SysAutoCodePackage{Template: "plugin", PackageName: "preview"}
	info := request.AutoCode{
		Abbreviation:    "user",
		HumpPackageName: "user",
		StructName:      "User",
		GenerateServer:  true,
	}
	s := &autoCodePackage{}
	code, injections, creates, err := s.templates(t.Context(), entity, info, false)
	if err != nil {
		t.Fatalf("templates: %v", err)
	}
	templateDir := filepath.Join(serverDir, "resource", "plugin", "server")
	pluginDir := filepath.Join(serverDir, "plugin", "preview")
	if got, want := code[filepath.Join(templateDir, "api", "api.go.tpl")], filepath.Join(pluginDir, "api", "user.go"); got != want {
		t.Errorf("API file = %q, want %q", got, want)
	}
	if got, want := creates[filepath.Join(templateDir, "plugin.go.tpl")], filepath.Join(pluginDir, "plugin.go"); got != want {
		t.Errorf("plugin file = %q, want %q", got, want)
	}
	routerPath := filepath.Join(pluginDir, "initialize", "router.go")
	injection, ok := injections[routerPath+"=>"+ast.TypePluginInitializeRouter].(*ast.PluginInitializeRouter)
	if !ok || injection.GroupName != "User" {
		t.Errorf("router injection = %+v, want User group", injection)
	}
}
