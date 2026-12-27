package system_test

import (
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestComputePasswordLogin(t *testing.T) {
	old := global.GVA_DB
	t.Cleanup(func() { global.GVA_DB = old })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	global.GVA_DB = db
	conn, _ := db.DB()
	defer conn.Close()
	if err := db.AutoMigrate(&system.SysUser{}, &system.SysAuthorityMenu{}, &system.SysBaseMenu{}, &instance.SSHKey{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&system.SysAuthority{AuthorityId: 9002, AuthorityName: "member"}).Error; err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", "")
	sub := "medai-pulse:user:7"
	hash := utils.BcryptHash("testPassword7")
	linked := system.SysUser{Username: "linked", UUID: uuid.New(), ExternalSub: &sub, AuthorityId: 9002, ComputeRole: "member", SessionVersion: 4, Password: hash}
	legacy := system.SysUser{Username: "legacy", UUID: uuid.New(), AuthorityId: 9002, Password: hash}
	for _, u := range []*system.SysUser{&linked, &legacy} {
		if err := db.Create(u).Error; err != nil {
			t.Fatal(err)
		}
	}
	login := func(u system.SysUser) (*system.SysUser, error) {
		return service.UserServiceApp.Login(&system.SysUser{Username: u.Username, Password: "testPassword7"})
	}
	if _, err := service.UserServiceApp.Login(&system.SysUser{Username: linked.Username, Password: "unknown"}); err == nil {
		t.Fatal("unknown password accepted")
	}
	if u, err := login(linked); err != nil || !u.LocalPasswordSet {
		t.Fatalf("existing password was not recognized: %v", err)
	}
	if u, err := login(linked); err != nil || u.ID != linked.ID || u.ComputeRole != "member" || u.SessionVersion != 4 {
		t.Fatalf("missing member grant: %v", err)
	}
	if u, err := login(legacy); err != nil || u.ID != legacy.ID || u.ComputeRole != "" {
		t.Fatalf("historical account gained privileges or lost access: %v", err)
	}
	t.Run("first local suspension preserves verified historical membership", func(t *testing.T) {
		sub := "medai-pulse:user:11"
		account := system.SysUser{Username: "historical", UUID: uuid.New(), ExternalSub: &sub, AuthorityId: 9002, Password: hash}
		if err := db.Create(&account).Error; err != nil {
			t.Fatal(err)
		}
		key := instance.SSHKey{OwnerID: account.ID, AccountUUID: account.UUID, AuthorityID: 9002, ComputeRole: "member", SessionVersion: 4, Fingerprint: "historical"}
		if err := db.Create(&key).Error; err != nil {
			t.Fatal(err)
		}
		for _, status := range []int{2, 1} {
			account.Enable = status
			if err := service.UserServiceApp.SetUserInfo(account); err != nil {
				t.Fatal(err)
			}
			if status == 2 {
				if _, err := login(account); err == nil {
					t.Fatal("disabled account logged in")
				}
			}
		}
		if user, err := login(account); err != nil || user.UUID == key.AccountUUID || user.ComputeRole != "member" || user.SessionVersion != 4 {
			t.Fatalf("offline login lost historical grant or revived the old session: %v", err)
		}
	})

	if err := db.Create(&system.SysAuthority{AuthorityId: 9001, AuthorityName: "readonly"}).Error; err != nil {
		t.Fatal(err)
	}
	t.Run("local demotion survives old upstream grant", func(t *testing.T) {
		sub := "medai-pulse:user:9"
		other := system.SysUser{Username: "limited", UUID: uuid.New(), ExternalSub: &sub, AuthorityId: 9002, ComputeRole: "member", SessionVersion: 4, LocalPasswordSet: true, Password: hash}
		if err := db.Create(&other).Error; err != nil {
			t.Fatal(err)
		}
		if err := service.UserServiceApp.SetUserAuthorities(888, other.ID, []uint{9001}); err != nil {
			t.Fatal(err)
		}
		pulse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"sub":"medai-pulse:user:9","compute_role":"member","session_version":4}`)
		}))
		defer pulse.Close()
		t.Setenv("MEDAI_PULSE_SSO_SECRET", strings.Repeat("s", 32))
		t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", pulse.URL+"/verify")
		for range 2 {
			if u, err := login(other); err != nil || u.AuthorityId != 9001 || u.ComputeRole != "readonly" || u.UUID == other.UUID {
				t.Fatalf("local restriction lost: %v", err)
			}
			t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", "")
		}
		if err := service.UserServiceApp.SetUserAuthorities(888, other.ID, []uint{9002}); err != nil {
			t.Fatal(err)
		}
		if u, err := login(other); err != nil || u.ComputeRole != "member" || u.AuthorityId != 9002 {
			t.Fatalf("offline restoration lost confirmed member role: %v", err)
		}
	})
	status := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"sub":"medai-pulse:user:7","compute_role":"readonly","session_version":5}`)
	}))
	defer status.Close()
	t.Setenv("MEDAI_PULSE_SSO_SECRET", strings.Repeat("s", 32))
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", status.URL+"/verify")
	for range 2 {
		if u, err := login(linked); err != nil || u.ID != linked.ID || u.AuthorityId != 9002 || u.ComputeRole != "member" || u.SessionVersion != 5 || u.UUID == linked.UUID {
			t.Fatalf("version update did not preserve local membership: %v", err)
		}
		t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", "")
	}

	before, err := login(linked)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []int{2, 1} {
		linked.Enable = v
		if err := service.UserServiceApp.SetUserInfo(linked); err != nil {
			t.Fatal(err)
		}
		if v == 2 {
			if _, err := login(linked); err == nil {
				t.Fatal("locally disabled account logged in")
			}
		}
	}
	if u, err := login(linked); err != nil || u.UUID == before.UUID {
		t.Fatalf("local reactivation revived revoked session: %v", err)
	}

	t.Run("delayed status cannot undo a local role change", func(t *testing.T) {
		sub := "medai-pulse:user:10"
		other := system.SysUser{Username: "racing", UUID: uuid.New(), ExternalSub: &sub, AuthorityId: 9002, ComputeRole: "member", SessionVersion: 4, LocalPasswordSet: true, Password: hash}
		if err := db.Create(&other).Error; err != nil {
			t.Fatal(err)
		}
		changed := make(chan error, 1)
		pulse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			changed <- service.UserServiceApp.SetUserAuthorities(888, other.ID, []uint{9001})
			io.WriteString(w, `{"sub":"medai-pulse:user:10","compute_role":"admin","session_version":5}`)
		}))
		defer pulse.Close()
		t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", pulse.URL+"/verify")
		u, err := login(other)
		select {
		case changeErr := <-changed:
			if changeErr != nil {
				t.Fatal(changeErr)
			}
		default:
			t.Fatal("login did not recheck status")
		}
		if err == nil && u.ComputeRole != "readonly" {
			t.Fatal("in-flight login retained the old role")
		}
		t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", "")
		if u, err := login(other); err != nil || u.ComputeRole != "readonly" || u.AuthorityId != 9001 {
			t.Fatalf("delayed response overwrote local demotion: %v", err)
		}
	})

	disabled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer disabled.Close()
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", disabled.URL+"/verify")
	for range 2 {
		if _, err := login(linked); err == nil {
			t.Fatal("disabled upstream account retained password login")
		}
		t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", "")
	}

	// A delayed active response at the suspended version must not undo a
	// revocation, even when the next login falls back to local state.
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", status.URL+"/verify")
	for range 2 {
		if _, err := login(linked); err == nil {
			t.Fatal("same-version status restored a suspended account")
		}
		t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", "")
	}
	restored := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"sub":"medai-pulse:user:7","compute_role":"admin","session_version":6}`)
	}))
	defer restored.Close()
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", restored.URL+"/verify")
	if u, err := login(linked); err != nil || u.SessionVersion != 6 || u.ComputeRole != "member" || u.AuthorityId != 9002 {
		t.Fatalf("newer status did not restore local membership: %v", err)
	}

	inactive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"sub":"medai-pulse:user:7","active":false,"session_version":7}`)
	}))
	defer inactive.Close()
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", inactive.URL+"/verify")
	for range 2 {
		if _, err := login(linked); err == nil {
			t.Fatal("explicitly inactive identity retained access")
		}
		t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", "")
	}
}
