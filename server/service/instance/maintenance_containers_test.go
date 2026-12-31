package instance

import (
	"context"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpuguard"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestMaintenanceContainersBindExactEngineAndCurrentInstance(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	old := global.GVA_DB
	global.GVA_DB = db
	defer func() { global.GVA_DB = old; conn, _ := db.DB(); _ = conn.Close() }()
	for _, sql := range []string{
		"CREATE TABLE instance(id INTEGER, name TEXT, container_id TEXT, gpu_device_ids TEXT, user_id INTEGER, node_id INTEGER, deleted_at DATETIME)",
		"CREATE TABLE sys_users(id INTEGER,nick_name TEXT,username TEXT,deleted_at DATETIME)",
		"CREATE TABLE compute_node(id INTEGER,docker_address TEXT,deleted_at DATETIME)",
		"CREATE TABLE training_runs(instance_id INTEGER,finished_at DATETIME)",
		"INSERT INTO sys_users VALUES(10,'成员甲','alpha',NULL)",
		"INSERT INTO training_runs VALUES(1,NULL),(1,'2026-12-30')",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec("INSERT INTO compute_node VALUES(2,?,NULL)", localDockerAddress).Error; err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("f", 64)
	if err := db.Exec(`INSERT INTO instance VALUES(1,'lab',?,'["gpu1","gpu2"]',10,2,NULL),(2,'old',?,NULL,10,2,'2026-12-29')`, id, id).Error; err != nil {
		t.Fatal(err)
	}
	active := []gpuguard.Container{{ID: id, Engine: "platform", Status: "running"}, {ID: id, Engine: "host"}, {ID: id[:12], Engine: "platform"}}
	result := MaintenanceContainers(context.Background(), active)
	if len(result) != 3 || result[0].Owner != "成员甲" || result[0].Assigned != 2 || result[0].Training != 1 || result[0].Name != "lab" || result[1].InstanceID != 0 || result[2].InstanceID != 0 {
		t.Fatalf("%+v", result)
	}
}
