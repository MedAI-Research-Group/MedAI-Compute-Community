package request

import (
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
)

func TestPersonalToolsAccess(t *testing.T) {
	sub := "linked-account"
	for _, tc := range []struct {
		name string
		user system.SysUser
		want bool
	}{
		{"local admin", system.SysUser{AuthorityId: 888}, true},
		{"linked admin", system.SysUser{AuthorityId: 888, ComputeRole: "admin", ExternalSub: &sub, SessionVersion: 3}, true},
		{"local member", system.SysUser{AuthorityId: 9002, ComputeRole: "member", LocalSelfService: true, SessionVersion: 1}, true},
		{"linked member", system.SysUser{AuthorityId: 9002, ComputeRole: "member", ExternalSub: &sub, SessionVersion: 1}, true},
		{"legacy", system.SysUser{AuthorityId: 9001}, false},
		{"historical local member", system.SysUser{AuthorityId: 9002}, false},
		{"unversioned member", system.SysUser{AuthorityId: 9002, ComputeRole: "member", ExternalSub: &sub}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := tc.user
			u.Enable = 1
			c := &CustomClaims{BaseClaims: BaseClaims{ID: 1, AuthorityId: u.AuthorityId, ComputeRole: u.ComputeRole, SessionVersion: u.SessionVersion}}
			if c.CanUsePersonalTools() != tc.want || u.CanUsePersonalTools() != tc.want {
				t.Fatal("unexpected personal tool access")
			}
			if u.AuthorityId == system.MedAIAdminAuthority && c.IsSelfServiceMember() {
				t.Fatal("admin incorrectly received member identity")
			}
			u.Enable = 2
			c.BaseClaims.ID = 0
			if u.CanUsePersonalTools() || c.CanUsePersonalTools() {
				t.Fatal("disabled user or missing caller ID")
			}
		})
	}
}
