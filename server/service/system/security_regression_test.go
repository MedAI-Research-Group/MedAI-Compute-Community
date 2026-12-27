package system

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestDatabaseIdentifierBoundary(t *testing.T) {
	for _, driver := range []string{"mysql", "pgx"} {
		if _, err := databaseDDL(driver, "medai_dev-1", ""); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"", "a.b", "two words", "bad'quote", strings.Repeat("b", 64)} {
			if _, err := databaseDDL(driver, name, ""); err == nil {
				t.Fatalf("accepted %q", name)
			}
			if _, err := databaseDDL(driver, "db", name); driver == "pgx" && name != "" && err == nil {
				t.Fatalf("accepted template %q", name)
			}
		}
	}
	if stmt, err := databaseDDL("pgx", "db", "template0"); err != nil || stmt != "CREATE DATABASE \"db\" WITH TEMPLATE \"template0\";" {
		t.Fatalf("%q: %v", stmt, err)
	}
}

func TestSQLiteBoundTableMetadata(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	old := global.GVA_DB
	global.GVA_DB = db
	defer func() { global.GVA_DB = old }()
	if err := db.Exec("CREATE TABLE \"sample data\" (id INTEGER PRIMARY KEY, title TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	cols, err := AutoCodeSqlite.GetColumn("", "sample data", "")
	if err != nil || len(cols) != 2 || !cols[0].PrimaryKey || cols[1].ColumnName != "title" {
		t.Fatalf("metadata %+v: %v", cols, err)
	}
}

func TestCodeTreeBoundary(t *testing.T) {
	old := global.GVA_CONFIG.AutoCode
	defer func() { global.GVA_CONFIG.AutoCode = old }()
	cfg := &global.GVA_CONFIG.AutoCode
	cfg.Root, cfg.Server, cfg.Web = t.TempDir(), "server", "web"
	tree, err := openCodeTree()
	if err != nil {
		t.Fatal(err)
	}
	defer tree.root.Close()
	if validCodeNames(".") || validCodeNames("a/b") || validCodeNames("a\\b") || !validCodeNames("demo_app") {
		t.Fatal("invalid component check")
	}
	for _, dir := range []string{t.TempDir(), filepath.Join(cfg.Root, "other")} {
		if err := tree.write(filepath.Join(dir, "data"), nil, true); err == nil {
			t.Fatal("escaped generated tree")
		}
	}
	for _, dir := range []string{"server", "web"} {
		name := filepath.Join(cfg.Root, dir, "plugin", "demo", "data")
		if err := tree.write(name, []byte("ok"), true); err != nil {
			t.Fatal(err)
		}
		if data, err := tree.read(name); err != nil || string(data) != "ok" {
			t.Fatal("readback failed")
		}
	}
	archive, err := AutoCodePlugin.PubPlug("demo")
	if err != nil {
		t.Fatal(err)
	}
	reader, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for _, dir := range []string{"server", "web"} {
		f, err := reader.Open("demo/" + dir + "/plugin/demo/data")
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(cfg.Root, "server", "link")); err == nil {
		if err := tree.write(filepath.Join(cfg.Root, "server", "link", "data"), nil, true); err == nil {
			t.Fatal("accepted symlink")
		}
	}
}
