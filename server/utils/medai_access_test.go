package utils_test

import (
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestPulseGPUWorkspace(t *testing.T) {
	secret := strings.Repeat("s", 32)
	status := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/status" || r.Header.Get("X-MedAI-SSO-Secret") != secret || !strings.Contains(string(body), `"research":true`) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		io.WriteString(w, `{"sub":"user1","session_version":3,"workspace_id":7}`)
	}))
	defer status.Close()
	t.Setenv("MEDAI_PULSE_SSO_SECRET", secret)
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", status.URL+"/verify")
	if utils.PulseGPUWorkspace(t.Context(), "user1", 3) != "7" ||
		utils.PulseGPUWorkspace(t.Context(), "user1", 2) != "" ||
		utils.PulseGPUWorkspace(t.Context(), "user2", 3) != "" {
		t.Fatal("workspace must match the verified subject and session")
	}
}

func TestOfflineComputeGrant(t *testing.T) {
	old := global.GVA_DB
	t.Cleanup(func() { global.GVA_DB = old })
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "grant.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	global.GVA_DB = db
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	if err := db.AutoMigrate(&system.SysUser{}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", "")
	sub := "medai-pulse:user:1"
	user := system.SysUser{UUID: uuid.New(), ExternalSub: &sub, AuthorityId: 9002, ComputeRole: "member", SessionVersion: 3}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	claims := request.CustomClaims{BaseClaims: request.BaseClaims{ID: user.ID, UUID: user.UUID, AuthorityId: 9002, ComputeRole: "member", SessionVersion: 3}}
	if err := utils.ValidateComputeSession(t.Context(), &claims); err != nil {
		t.Fatal(err)
	}
	if err := utils.RequireCurrentComputeGrant(t.Context(), &user); err != utils.ErrMedAIAccessUnavailable {
		t.Fatalf("unattended start did not require online confirmation: %v", err)
	}
	claims.SessionVersion = 2
	if utils.ValidateComputeSession(t.Context(), &claims) == nil {
		t.Fatal("obsolete grant accepted offline")
	}

	claims.SessionVersion = 3
	status := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"sub":"medai-pulse:user:1","compute_role":"member","session_version":4}`)
	}))
	defer status.Close()
	t.Setenv("MEDAI_PULSE_SSO_SECRET", strings.Repeat("s", 32))
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", status.URL+"/verify")
	for range 2 {
		if utils.ValidateComputeSession(t.Context(), &claims) == nil {
			t.Fatal("revoked grant restored after disconnect")
		}
		t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", "")
	}

	if err := db.AutoMigrate(&instance.SSHKey{}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, sub      string
		version        uint64
		online, denied bool
	}{
		{"offline", "medai-pulse:user:2", 0, false, false},
		{"online", "medai-pulse:user:3", 0, true, false},
		{"matching version", "medai-pulse:user:4", 3, false, false},
		{"obsolete key", "medai-pulse:user:5", 4, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			legacy := system.SysUser{UUID: uuid.New(), ExternalSub: &tc.sub, AuthorityId: 9002, SessionVersion: tc.version}
			claims.SessionVersion = max(3, tc.version)
			if err := db.Create(&legacy).Error; err != nil {
				t.Fatal(err)
			}
			claims.BaseClaims.ID, claims.UUID = legacy.ID, legacy.UUID
			if utils.ValidateComputeSession(t.Context(), &claims) == nil {
				t.Fatal("historical authority alone granted member access")
			}
			key := instance.SSHKey{OwnerID: legacy.ID, AccountUUID: legacy.UUID, AuthorityID: 9002, ComputeRole: "member", SessionVersion: 3, Fingerprint: tc.name}
			if err := db.Create(&key).Error; err != nil {
				t.Fatal(err)
			}
			if tc.online {
				online := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					io.WriteString(w, `{"sub":"medai-pulse:user:3","compute_role":"admin","session_version":3}`)
				}))
				defer online.Close()
				t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", online.URL+"/verify")
			}
			for range 2 {
				if err := utils.ValidateComputeSession(t.Context(), &claims); (err != nil) != tc.denied {
					t.Fatalf("expected denial %t, got %v", tc.denied, err)
				}
			}
		})
	}
}
