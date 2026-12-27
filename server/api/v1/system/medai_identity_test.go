package system_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	api "github.com/flipped-aurora/gin-vue-admin/server/api/v1/system"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

func TestPulseFirstBinding(t *testing.T) {
	oldDB, oldLog, oldJWT := global.GVA_DB, global.GVA_LOG, global.GVA_CONFIG.JWT
	t.Cleanup(func() {
		global.GVA_DB, global.GVA_LOG, global.GVA_CONFIG.JWT = oldDB, oldLog, oldJWT
	})
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	global.GVA_DB, global.GVA_LOG = db, zap.NewNop()
	global.GVA_CONFIG.JWT.SigningKey = "test-signing-key"
	global.GVA_CONFIG.JWT.ExpiresTime = "1h"
	global.GVA_CONFIG.JWT.BufferTime = "10m"
	if err := db.AutoMigrate(&system.SysUser{}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint{888, 9001, 9002} {
		if err := db.Create(&system.SysAuthority{AuthorityId: id}).Error; err != nil {
			t.Fatal(err)
		}
	}
	pulse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct{ Code string }
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.HasPrefix(input.Code, "b") {
			fmt.Fprint(w, `{"sub":"medai-pulse:user:9","user_id":9,"username":"historical","name":"Historical","active":true,"compute_role":"admin"}`)
			return
		}
		fmt.Fprint(w, `{"sub":"medai-pulse:user:8","user_id":8,"username":"newuser","name":"New User","active":true,"compute_role":"admin","session_version":2}`)
	}))
	defer pulse.Close()
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", pulse.URL)
	t.Setenv("MEDAI_PULSE_SSO_SECRET", strings.Repeat("x", 32))
	router := gin.New()
	router.POST("/exchange", new(api.BaseApi).ExchangeMedAIPulseSSO)
	for _, tc := range []struct {
		code      string
		role      string
		authority uint
	}{
		{"a", "member", 9002},
		{"b", "readonly", 9001},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/exchange", strings.NewReader(`{"code":"`+strings.Repeat(tc.code, 43)+`"}`)))
		var reply struct {
			Data struct {
				User  system.SysUser
				Token string
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		u := reply.Data.User
		if reply.Data.Token == "" || u.ComputeRole != tc.role || u.AuthorityId != tc.authority || len(u.Authorities) != 1 || u.Authorities[0].AuthorityId != tc.authority {
			t.Fatalf("Pulse admin first binding: HTTP %d, role %q, authority %d", w.Code, u.ComputeRole, u.AuthorityId)
		}
	}
}
