package system_test

import (
	"encoding/json"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	req "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/system"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestComputeRoleManagement(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	old := global.GVA_DB
	global.GVA_DB = db
	conn, _ := db.DB()
	t.Cleanup(func() { global.GVA_DB = old; conn.Close() })
	if err := db.AutoMigrate(&system.SysUser{}, &instance.SSHKey{}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint{888, 9001, 9002} {
		if err := db.Create(&system.SysAuthority{AuthorityId: id}).Error; err != nil {
			t.Fatal(err)
		}
	}
	sub := "medai-pulse:user:17"
	linked := system.SysUser{Username: "linked", UUID: uuid.New(), ExternalSub: &sub, ComputeRole: "member", PulseRole: "member", SessionVersion: 7, LocalAuthorityLimit: 9001, AuthorityId: 9002}
	local := system.SysUser{Username: "local", UUID: uuid.New(), AuthorityId: 9002}
	for _, u := range []*system.SysUser{&linked, &local} {
		if err := db.Create(u).Error; err != nil {
			t.Fatal(err)
		}
	}
	users := service.UserServiceApp
	oldSub := "medai-pulse:user:18"
	legacy := system.SysUser{Username: "legacy", UUID: uuid.New(), ExternalSub: &oldSub, AuthorityId: 9001, ComputeRole: "readonly"}
	if err := db.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	if err := users.SetUserAuthorities(888, legacy.ID, []uint{9002}); err == nil {
		t.Fatal("assigned self-service without a session version")
	}
	if err := users.EditUser(888, req.ChangeUserInfo{ID: legacy.ID, AuthorityIds: []uint{9002}}); err == nil {
		t.Fatal("assigned self-service through profile without a session version")
	}
	if got, err := users.FindUserById(int(legacy.ID)); err != nil || got.UUID != legacy.UUID || got.ComputeRole != "readonly" || !got.ComputeAccessEnabled() {
		t.Fatalf("rejected assignment disrupted readonly access: %+v, %v", got, err)
	}
	list := func(name string) system.SysUser {
		t.Helper()
		q := req.GetUserList{Username: name}
		q.Page, q.PageSize = 1, 10
		rows, total, err := users.GetUserInfoList(q)
		if err != nil || total != 1 {
			t.Fatalf("list %s: %d, %v", name, total, err)
		}
		data, err := json.Marshal(rows)
		if err != nil {
			t.Fatal(err)
		}
		var result []struct {
			system.SysUser
			PulseLinked *bool `json:"pulseLinked"`
		}
		if err := json.Unmarshal(data, &result); err != nil || len(result) != 1 || result[0].PulseLinked == nil || *result[0].PulseLinked != (name == "linked") {
			t.Fatalf("invalid account marker: %s", data)
		}
		return result[0].SysUser
	}
	list("local")
	list("linked")
	var invalid req.ChangeUserInfo
	if json.Unmarshal([]byte(`{"authorityIds":null}`), &invalid) == nil && invalid.AuthorityIds == nil {
		t.Fatal("null role selection was treated as a profile-only edit")
	}
	if err := users.SetUserAuthorities(888, linked.ID, []uint{888}); err != nil {
		t.Fatal(err)
	}
	admin := list("linked")
	if admin.AuthorityId != 888 || admin.ComputeRole != "admin" || len(admin.Authorities) != 1 || admin.Authorities[0].AuthorityId != 888 || admin.UUID == linked.UUID {
		t.Fatalf("promotion failed: %+v", admin)
	}
	for _, ids := range [][]uint{nil, {}, {9002, 888}, {777}} {
		if err := users.SetUserAuthorities(888, linked.ID, ids); err == nil {
			t.Fatalf("accepted %v", ids)
		}
	}
	if err := users.SetUserAuthorities(9002, linked.ID, []uint{9002}); err == nil {
		t.Fatal("member changed roles")
	}
	if err := users.SetUserAuthorities(888, linked.ID, []uint{888}); err != nil {
		t.Fatal(err)
	}
	current, err := users.FindUserById(int(linked.ID))
	if err != nil || current.UUID != admin.UUID || current.SessionVersion != 7 || current.ComputeRole != "admin" {
		t.Fatalf("session or assignment changed: %+v, %v", current, err)
	}
	if err := users.SetUserAuthorities(888, local.ID, []uint{888, 9002}); err != nil {
		t.Fatal(err)
	}
	if got := list("local"); got.UUID != local.UUID || got.AuthorityId != 888 || len(got.Authorities) != 2 || got.ComputeRole != "" {
		t.Fatalf("independent account changed: %+v", got)
	}
	edit := req.ChangeUserInfo{ID: linked.ID, NickName: "updated", Enable: 1}
	if err := users.EditUser(888, req.ChangeUserInfo{ID: 999}); err == nil {
		t.Fatal("reported success for an absent user")
	}
	if err := users.EditUser(888, edit); err != nil {
		t.Fatal(err)
	}
	if got := list("linked"); got.NickName != "updated" || got.UUID != admin.UUID || got.AuthorityId != 888 {
		t.Fatalf("profile edit affected assignment: %+v", got)
	}
	edit.NickName = "rejected"
	for _, ids := range [][]uint{{}, {888, 9002}, {777}} {
		edit.AuthorityIds = ids
		if err := users.EditUser(888, edit); err == nil {
			t.Fatalf("accepted invalid edit %v", ids)
		}
	}
	edit.AuthorityIds = []uint{9001}
	if err := users.EditUser(9002, edit); err == nil {
		t.Fatal("member changed roles via profile")
	}
	if err := db.Exec("CREATE TRIGGER reject_profile BEFORE UPDATE OF nick_name ON sys_users WHEN NEW.nick_name = 'rejected' BEGIN SELECT RAISE(ABORT, 'private database error'); END").Error; err != nil {
		t.Fatal(err)
	}
	if err := users.EditUser(888, edit); err == nil {
		t.Fatal("profile failure was ignored")
	}
	if got := list("linked"); got.NickName != "updated" || got.UUID != admin.UUID || got.ComputeRole != "admin" || got.AuthorityId != 888 || len(got.Authorities) != 1 || got.Authorities[0].AuthorityId != 888 {
		t.Fatalf("failed edit partially committed: %+v", got)
	}
	edit.NickName = "saved"
	if err := users.EditUser(888, edit); err != nil {
		t.Fatal(err)
	}
	if got := list("linked"); got.NickName != "saved" || got.UUID == admin.UUID || got.ComputeRole != "readonly" || got.AuthorityId != 9001 || len(got.Authorities) != 1 || got.Authorities[0].AuthorityId != 9001 {
		t.Fatalf("inconsistent edit: %+v", got)
	}
	edit.Enable = 2
	edit.AuthorityIds = nil
	if err := users.EditUser(888, edit); err != nil {
		t.Fatal(err)
	}
	disabled := list("linked")
	if err := users.SetUserAuthorities(888, linked.ID, []uint{888}); err != nil {
		t.Fatal(err)
	}
	if got := list("linked"); got.Enable != 2 || got.UUID == disabled.UUID || got.ComputeRole != "admin" {
		t.Fatalf("appointment changed disabled status or retained credentials: %+v", got)
	}
}
