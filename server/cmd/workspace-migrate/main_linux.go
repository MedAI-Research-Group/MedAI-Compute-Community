// Offline operator tool for the single-node SQLite deployment. It never
// initializes the application, starts background jobs or opens an HTTP port.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	var req service.MigrationRequest
	path := flag.String("db", "", "absolute path to existing SQLite database")
	flag.StringVar(&req.Action, "action", "preview", "preview, apply or rollback")
	flag.UintVar(&req.Directory, "directory", 0, "one reviewed workspace ID")
	flag.StringVar(&req.Approve, "approve", "", "original preview Approval")
	flag.StringVar(&req.Image, "image", "", "reviewed immutable environment image ID for a stopped instance")
	flag.Int64Var(&req.DiskGiB, "disk-gib", 0, "replacement system disk GiB")
	offline := flag.Bool("offline", false, "confirm independent backup, stopped service and exclusive access")
	flag.Parse()
	if flag.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	for _, p := range []string{*path, os.Getenv("EVAL_WORKSPACE_ROOT"), os.Getenv("EVAL_DATASETS_ROOT")} {
		resolved, err := filepath.EvalSymlinks(p)
		if err != nil || !filepath.IsAbs(p) || p == "/" || p != resolved {
			return errors.New("require absolute canonical database and storage paths")
		}
	}
	info, err := os.Stat(*path)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("missing database")
	}
	mode := "ro"
	if req.Action != "preview" {
		if !*offline || req.Approve == "" || req.Directory == 0 || (req.Action != "apply" && req.Action != "rollback") {
			return errors.New("require apply or rollback, -offline, -directory and -approve")
		}
		mode = "rw"
	}
	uri := url.URL{Scheme: "file", Path: *path, RawQuery: "mode=" + mode}
	db, err := gorm.Open(sqlite.Open(uri.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return err
	}
	conn, err := db.DB()
	if err != nil {
		return err
	}
	defer conn.Close()
	global.GVA_DB = db
	ctx, cancel := context.WithTimeout(context.Background(), 24*time.Hour)
	defer cancel()
	out := json.NewEncoder(os.Stdout)
	if mode == "ro" {
		rows, err := service.PreviewWorkspaceMigration(ctx)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if err := out.Encode(r); err != nil {
				return err
			}
		}
		return nil
	}
	result, err := service.MigrateWorkspace(ctx, req)
	if err != nil {
		result = err.Error()
	}
	if encodeErr := out.Encode(map[string]any{"directory": req.Directory, "action": req.Action, "result": result}); encodeErr != nil {
		return encodeErr
	}
	return err
}
