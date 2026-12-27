package utils_test

import (
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/google/uuid"
)

func TestIndependentLoginSessions(t *testing.T) {
	account := &system.SysUser{Username: "same-account", UUID: uuid.New(), AuthorityId: 888}
	first, a, err := utils.LoginToken(account)
	if err != nil {
		t.Fatal(err)
	}
	second, b, err := utils.LoginToken(account)
	if err != nil {
		t.Fatal(err)
	}
	if a.RegisteredClaims.ID == "" || a.RegisteredClaims.ID == b.RegisteredClaims.ID || first == second {
		t.Fatal("repeated logins must not share revocation or password setup state")
	}
}
