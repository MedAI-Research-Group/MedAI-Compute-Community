package system

import (
	"encoding/json"
	"strings"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestHostAccountSnapshot(t *testing.T) {
	var s accountSnapshot
	const snapshot = `{"at":123,"gpuSeconds":120,"cards":{"GPU-a":0},"journal":[{"at":120,"kind":"stop","uid":1000007,"id":"private-cursor"},{"at":119,"kind":"kill","uid":1000008}],"jobs":{"private-process-key":{"card":0,"pid":77,"mib":512,"since":115}}}`
	if err := json.Unmarshal([]byte(snapshot), &s); err != nil || s.At != 123 || s.GPUSeconds != 120 || len(s.Jobs) != 1 {
		t.Fatalf("snapshot decode %v: %+v", err, s)
	}
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.AutoMigrate(&model.RuntimeIdentity{}, &model.GPUSharingEvent{}); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"CREATE TABLE sys_users(id INTEGER, uuid TEXT, external_sub TEXT, nick_name TEXT, deleted_at TEXT)",
		"INSERT INTO sys_users VALUES (7, 'rotating', 'stable-subject', '小张', NULL), (8, 'different', NULL, '错误用户', NULL)",
	} {
		if err = db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []any{
		&model.RuntimeIdentity{OwnerID: 7, UnixID: 1000007, AccountUUID: uuid.NewSHA1(uuid.NameSpaceOID, []byte("stable-subject")).String()},
		&model.RuntimeIdentity{OwnerID: 8, UnixID: 1000008, AccountUUID: "old"},
		&model.GPUSharingEvent{UUID: "GPU-a", Action: "host_return"},
		&model.GPUSharingEvent{UUID: "GPU-a", Action: "host_release", HostAccount: "ddf"},
		&model.GPUSharingEvent{UUID: "GPU-a", Action: "borrow"},
	} {
		if err = db.Create(r).Error; err != nil {
			t.Fatal(err)
		}
	}
	other, err := (accountSnapshot{}).events(db, "ddf")
	if err != nil || len(other) != 1 || other[0].Kind != "host_release" {
		t.Fatal("cross-account reservation history", err, other)
	}
	events, err := s.events(db, "scj")
	if err != nil || len(events) != 3 || events[0].Owner != "小张" || events[1].Owner != "" || events[2].Cards != "0" || events[2].Kind != "host_return" {
		t.Fatalf("account events: %v %+v", err, events)
	}
	out, err := json.Marshal(events)
	if err != nil || strings.Contains(string(out), "private-") {
		t.Fatal("private snapshot metadata exposed")
	}
}
