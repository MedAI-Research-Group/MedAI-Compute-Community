package integration

import (
	"fmt"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/google/uuid"
)

func TestLocalSelfService(t *testing.T) {
	f := newFileFixture(t)
	const roles = "/user/setUserAuthorities"
	if _, err := utils.GetCasbin().AddPolicy("888", roles, "POST"); err != nil {
		t.Fatal(err)
	}
	const password = "local-fixture-only"
	local := system.SysUser{UUID: uuid.New(), Username: "local-fixture", Password: utils.BcryptHash(password), AuthorityId: 9002}
	if err := f.db.Create(&local).Error; err != nil {
		t.Fatal(err)
	}
	login := func(want bool) string {
		t.Helper()
		var result struct {
			Token string
			User  struct {
				ID                                     uint
				UUID                                   uuid.UUID
				CanManageInstances, CanCreateInstances bool
			}
		}
		expectFileResponse(t, f.json("POST", "/base/login", "", map[string]string{"username": local.Username, "password": password}), 0, &result)
		u := result.User
		if result.Token == "" || u.ID != local.ID || u.UUID != local.UUID || u.CanCreateInstances != want || u.CanManageInstances != want {
			t.Fatalf("wrong local identity or access: %+v", u)
		}
		return result.Token
	}
	change := func(allow bool) {
		t.Helper()
		expectFileResponse(t, f.json("POST", roles, f.admin, map[string]any{"ID": local.ID, "localSelfService": allow}), 0, nil)
	}
	expectFileResponse(t, f.json("POST", roles, f.admin, map[string]any{"ID": local.ID, "authorityIds": []uint{9002}}), 0, nil)
	old := login(false)
	expectFileResponse(t, f.call("GET", sharingPath, old, "", nil, nil), 7, nil)
	change(true)
	if f.call("GET", "/user/getUserInfo", old, "", nil, nil).Code != 401 {
		t.Fatal("previous session survived promotion")
	}
	member := login(true)
	var granted system.SysUser
	if err := f.db.First(&granted, local.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := utils.RequireCurrentComputeGrant(t.Context(), &granted); err != nil {
		t.Fatalf("local member cannot schedule training: %v", err)
	}
	var report struct{ Accounts []struct{ ID uint } }
	expectFileResponse(t, f.call("GET", sharingPath, f.admin, "", nil, nil), 0, &report)
	if len(report.Accounts) != 1 || report.Accounts[0].ID != local.ID {
		t.Fatal("missing local contributor choice", report)
	}
	expectFileResponse(t, f.call("GET", sharingPath, member, "", nil, nil), 0, nil)
	expectFileResponse(t, f.json("POST", roles, member, map[string]any{"ID": local.ID, "localSelfService": true}), 7, nil)
	expectFileResponse(t, f.call("POST", fmt.Sprintf("/instance/stopInstance?ID=%d", f.id), member, "", nil, nil), 7, nil)
	change(true)
	expectFileResponse(t, f.call("GET", sharingPath, member, "", nil, nil), 0, nil)
	change(false)
	if utils.RequireCurrentComputeGrant(t.Context(), &granted) == nil {
		t.Fatal("revoked training authorization")
	}
	if f.call("GET", sharingPath, member, "", nil, nil).Code != 401 {
		t.Fatal("revoked session still active")
	}
	login(false)
	change(true)
	if f.call("GET", sharingPath, member, "", nil, nil).Code != 401 {
		t.Fatal("prior session revived on re-grant")
	}
	expectFileResponse(t, f.json("POST", roles, f.admin, map[string]any{"ID": local.ID, "authorityIds": []uint{9002, 9001}}), 0, nil)
	login(false)
	expectFileResponse(t, f.json("POST", roles, f.admin, map[string]any{"ID": local.ID, "localSelfService": true}), 7, nil)
	expectFileResponse(t, f.json("POST", roles, f.admin, map[string]any{"ID": local.ID, "authorityIds": []uint{9002}, "localSelfService": true}), 7, nil)
	linked, _ := f.memberLogin(t)(1)
	expectFileResponse(t, f.json("POST", roles, f.admin, map[string]any{"ID": linked, "localSelfService": true}), 7, nil)
}
