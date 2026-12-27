package system

import (
	"context"
	"strings"
	"testing"

	sysModel "github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/glebarez/sqlite"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

func TestInitialAdminCredentials(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetMaxOpenConns(1)
	if err := db.AutoMigrate(&sysModel.SysUser{}, &sysModel.SysAuthority{}); err != nil {
		t.Fatal(err)
	}
	roles := []sysModel.SysAuthority{{AuthorityId: 888}, {AuthorityId: 9528}}
	if err := db.Create(&roles).Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), "db", db)
	ctx = context.WithValue(ctx, new(initAuthority).InitializerName(), roles)
	init := new(initUser)
	for _, invalid := range []any{nil, 123, "", strings.Repeat(" ", 12), strings.Repeat("x", 11), strings.Repeat("密", 25)} {
		attempt := ctx
		if invalid != nil {
			attempt = context.WithValue(ctx, "adminPassword", invalid)
		}
		if _, err := init.InitializeData(attempt); err == nil {
			t.Fatal("accepted invalid initialization password")
		}
	}
	password := strings.Repeat("x", 12)
	if _, err := init.InitializeData(context.WithValue(ctx, "adminPassword", password)); err != nil {
		t.Fatal(err)
	}
	var users []sysModel.SysUser
	if err := db.Find(&users).Error; err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || users[0].Username != "admin" || !init.DataInserted(ctx) {
		t.Fatal("expected a single initialized admin")
	}
	if bcrypt.CompareHashAndPassword([]byte(users[0].Password), []byte(password)) != nil {
		t.Fatal("admin password mismatch")
	}
}
