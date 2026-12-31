package initialize

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	gormadapter "github.com/casbin/gorm-adapter/v3"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	systemResponse "github.com/flipped-aurora/gin-vue-admin/server/model/system/response"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
	"gorm.io/gorm"
)

const testSSOSecret = "disposable-compute-integration-test-secret"

func TestMedAIPulseSSO(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "compute.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	global.GVA_DB = db
	global.GVA_LOG = zap.NewNop()
	global.GVA_CONFIG.JWT.SigningKey = "disposable-integration-jwt-key"
	global.GVA_CONFIG.JWT.ExpiresTime = "2h"
	global.GVA_CONFIG.JWT.BufferTime = "10m"
	OtherInit()
	RegisterTables()
	authorities := []system.SysAuthority{
		{AuthorityId: 888, AuthorityName: "管理员", DefaultRouter: "dashboard"},
		{AuthorityId: 9001, AuthorityName: "成员", DefaultRouter: "dashboard"},
		{AuthorityId: 9002, AuthorityName: "只读成员", DefaultRouter: "dashboard"},
	}
	if err := db.Create(&authorities).Error; err != nil {
		t.Fatal(err)
	}
	if err := seedMenus(db, &authorities[0], &authorities[1]); err != nil {
		t.Fatal(err)
	}
	local := system.SysUser{UUID: uuid.New(), Username: "admin", NickName: "本地管理员", AuthorityId: 888}
	if err := db.Create(&local).Error; err != nil {
		t.Fatal(err)
	}

	identities := map[string]map[string]any{
		strings.Repeat("a", 43): {"sub": "medai-pulse:user:42", "user_id": 42, "username": "admin",
			"name": "普通成员", "compute_role": "admin", "session_version": 1, "active": true},
		strings.Repeat("v", 43): {"sub": "medai-pulse:user:42", "user_id": 42, "username": "admin",
			"name": "未核验成员", "compute_role": "member", "active": true},
		strings.Repeat("m", 43): {"sub": "medai-pulse:user:42", "user_id": 42, "username": "admin",
			"name": "自助成员", "compute_role": "member", "session_version": 1, "active": true},
		strings.Repeat("b", 43): {"sub": "medai-pulse:user:42", "user_id": 42, "username": "renamed",
			"name": "修改后的姓名", "session_version": 3, "compute_role": "admin", "active": true},
		strings.Repeat("c", 43): {"sub": "medai-pulse:user:42", "user_id": 42, "username": "renamed",
			"name": "修改后的姓名", "session_version": 3, "compute_role": "readonly", "active": true},
	}
	var currentRole atomic.Value
	var version atomic.Uint64
	var statusUnavailable atomic.Bool
	pauseNextStatus := make(chan func(), 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("X-MedAI-SSO-Secret") != testSSOSecret {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Path == "/api/internal/compute-sso/status" {
			if statusUnavailable.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			var request struct{ Sub string }
			if json.NewDecoder(r.Body).Decode(&request) != nil || request.Sub != "medai-pulse:user:42" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			status := map[string]any{"sub": request.Sub, "compute_role": currentRole.Load(), "session_version": version.Load()}
			select {
			case pause := <-pauseNextStatus:
				pause()
			default:
			}
			_ = json.NewEncoder(w).Encode(status)
			return
		}
		if r.URL.Path != "/api/internal/compute-sso/verify" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var request struct{ Code string }
		if json.NewDecoder(r.Body).Decode(&request) != nil || identities[request.Code] == nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		currentRole.Store(identities[request.Code]["compute_role"])
		v, _ := identities[request.Code]["session_version"].(int)
		version.Store(uint64(v))
		_ = json.NewEncoder(w).Encode(identities[request.Code])
	}))
	defer upstream.Close()
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", upstream.URL+"/api/internal/compute-sso/verify")
	t.Setenv("MEDAI_PULSE_SSO_SECRET", testSSOSecret)

	router := Routers()
	if utils.GetCasbin() == nil {
		t.Fatal("Casbin unavailable")
	}
	if err := seedAPIs(db, router.Routes()); err != nil {
		t.Fatal(err)
	}
	const resetPath = "/instance/resetPassword"
	const createPath = "/instance/createInstance"
	var seededReset int64
	if err := db.Model(&gormadapter.CasbinRule{}).Where("ptype = ? AND v0 = ? AND v1 = ? AND v2 = ?", "p", "888", resetPath, "POST").Count(&seededReset).Error; err != nil || seededReset != 1 {
		t.Errorf("reset route must be seeded for administrators: count %d, error %v", seededReset, err)
	}
	if err := db.Where("v1 = ?", resetPath).Delete(&gormadapter.CasbinRule{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("path = ?", resetPath).Delete(&system.SysApi{}).Error; err != nil {
		t.Fatal(err)
	}
	stale := []gormadapter.CasbinRule{
		{Ptype: "p", V0: "9001", V1: "/portForward/createPortForward", V2: "POST"},
		{Ptype: "p", V0: "9001", V1: resetPath, V2: "POST"},
		{Ptype: "p", V0: "9001", V1: createPath, V2: "POST"},
		{Ptype: "p", V0: "9002", V1: createPath, V2: "POST"},
		{Ptype: "p", V0: "9002", V1: "/instance/*", V2: "POST"},
		{Ptype: "p", V0: "9100", V1: createPath, V2: "POST"},
	}
	if err := db.Create(&stale).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := EnsureMedAIReadOnlyRoles(); err != nil {
			t.Fatal(err)
		}
	}
	var createRoles []string
	if err := db.Model(&gormadapter.CasbinRule{}).Where("ptype = ? AND v1 = ? AND v2 = ?", "p", createPath, "POST").Pluck("v0", &createRoles).Error; err != nil {
		t.Fatal(err)
	}
	slices.Sort(createRoles)
	if !slices.Equal(createRoles, []string{"888", "9002"}) {
		t.Fatalf("only administrators and SSO members should have the create policy: %v", createRoles)
	}
	call := func(method, path, body, token, secret string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Token", token)
		request.Header.Set("X-MedAI-SSO-Secret", secret)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		return recorder
	}
	assertDenied := func(endpoint string, result *httptest.ResponseRecorder) {
		t.Helper()
		var envelope struct {
			Code int
			Msg  string
		}
		if err := json.Unmarshal(result.Body.Bytes(), &envelope); err != nil ||
			result.Code != http.StatusOK || envelope.Code != 7 || envelope.Msg != "没有权限" {
			t.Errorf("expected a permission error for %s, got HTTP %d %s", endpoint, result.Code, result.Body.String())
		}
	}
	exchange := func(letter string) systemResponse.LoginResponse {
		t.Helper()
		result := call("POST", "/base/sso/exchange", `{"code":"`+strings.Repeat(letter, 43)+`"}`, "", "")
		var envelope struct {
			Code int
			Data systemResponse.LoginResponse
		}
		if err := json.Unmarshal(result.Body.Bytes(), &envelope); err != nil ||
			result.Code != 200 || envelope.Code != 0 || envelope.Data.Token == "" || envelope.Data.ExpiresAt <= 0 {
			t.Fatalf("exchange failed: HTTP %d, %s", result.Code, result.Body.String())
		}
		cookies := result.Result().Cookies()
		if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].Name != "medai_tianqi_session" {
			t.Fatal("exchange must issue the standard HttpOnly session cookie")
		}
		return envelope.Data
	}

	if invalid := call("POST", "/base/sso/exchange", `{"code":"`+strings.Repeat("v", 43)+`"}`, "", ""); invalid.Code != 401 {
		t.Fatalf("unversioned member grant got HTTP %d", invalid.Code)
	}
	localToken, _, err := utils.LoginToken(&local)
	if err != nil {
		t.Fatal(err)
	}
	first := exchange("a")
	if first.User.AuthorityId != 9002 || first.User.ComputeRole != "member" {
		t.Fatal("new Pulse administrator must start as a compute member")
	}
	const rolesPath = "/user/setUserAuthorities"
	const listPath = "/user/getUserList"
	const listBody = `{"page":1,"pageSize":10,"username":"mp_admin"}`
	changeRole := func(authority uint) {
		t.Helper()
		body := fmt.Sprintf(`{"ID":%d,"authorityIds":[%d]}`, first.User.ID, authority)
		w := call("POST", rolesPath, body, localToken, "")
		var reply struct{ Code int }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Code != 0 {
			t.Fatalf("set role %d: HTTP %d %s", authority, w.Code, w.Body)
		}
	}
	changeRole(9001)
	readonly := exchange("a")
	if readonly.User.AuthorityId != 9001 || readonly.User.ID == local.ID || readonly.User.Username != "mp_admin" ||
		readonly.User.NickName != "普通成员" || len(readonly.User.Authorities) != 1 ||
		readonly.User.Authorities[0].AuthorityId != 9001 {
		t.Fatalf("unexpected read-only account: %+v", readonly.User)
	}
	checkFirstPassword(t, call, readonly)
	var unchanged system.SysUser
	if err := db.First(&unchanged, local.ID).Error; err != nil {
		t.Fatal(err)
	}
	if unchanged.UUID != local.UUID || unchanged.Username != "admin" || unchanged.AuthorityId != 888 {
		t.Fatal("SSO changed the local administrator account")
	}
	legacy := system.SysUser{UUID: uuid.New(), Username: "member1", AuthorityId: 9001}
	if err := db.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	legacyToken, _, err := utils.LoginToken(&legacy)
	if err != nil {
		t.Fatal(err)
	}
	own := instance.Instance{UserId: ptr(int64(readonly.User.ID)), Name: ptr("own")}
	other := instance.Instance{UserId: ptr(int64(local.ID)), Name: ptr("other")}
	if err := db.Create(&own).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	assertRestricted := func(token string) {
		for _, endpoint := range []string{
			"POST " + createPath,
			"PUT /instance/updateInstance",
			"DELETE /instance/deleteInstance", "DELETE /instance/deleteInstanceByIds",
			"POST /instance/startInstance", "POST /instance/stopInstance", "POST /instance/restartInstance",
			"GET /hostSystem/devComponents", "POST /hostSystem/devComponents", "DELETE /hostSystem/devComponents",
			"POST /hostSystem/gpuMaintenance",
			"POST /instance/startContainer", "POST /instance/stopContainer", "POST /instance/restartContainer",
			"POST /portForward/createPortForward", "PUT /portForward/updatePortForward",
			"DELETE /portForward/deletePortForward", "GET /portForward/getPortForwardList",
			"POST /user/admin_register", "POST /authority/createAuthority", "POST /casbin/updateCasbin",
			"POST /computeNode/createComputeNode", "POST /productSpec/createProductSpec",
			"POST /imageRegistry/createImageRegistry", "POST /system/setSystemConfig",
		} {
			method, path, _ := strings.Cut(endpoint, " ")
			// Exercise a foreign target even when a member can manage their own.
			assertDenied(endpoint, call(method, path+fmt.Sprintf("?ID=%d&IDs[]=%d", other.ID, other.ID), "{}", token, ""))
		}
	}
	assertRestricted(readonly.Token)
	assertRestricted(legacyToken)
	for _, token := range []string{readonly.Token, legacyToken} {
		assertDenied("legacy Remote-SSH", call("GET", fmt.Sprintf("/instance/remoteSSH?ID=%d", own.ID), "", token, ""))
		assertDenied("legacy password reset", call("POST", "/instance/resetPassword", "{}", token, ""))
		assertDenied("legacy password reveal", call("POST", "/instance/revealPassword", fmt.Sprintf(`{"id":%d}`, own.ID), token, ""))
		assertDenied("terminal", call("GET", "/instance/terminal", "", token, ""))
		assertDenied("logs", call("GET", "/instance/getContainerLogs", "", token, ""))
	}
	for _, endpoint := range []string{
		"GET /system/hostMetrics", "GET /instance/getInstanceList", "GET /user/getUserInfo",
		fmt.Sprintf("GET /instance/findInstance?ID=%d", own.ID),
	} {
		method, path, _ := strings.Cut(endpoint, " ")
		result := call(method, path, "", readonly.Token, "")
		var envelope struct{ Code int }
		if json.Unmarshal(result.Body.Bytes(), &envelope) != nil || result.Code != 200 || envelope.Code != 0 {
			t.Errorf("expected successful read for %s, got HTTP %d %s", endpoint, result.Code, result.Body.String())
		}
	}
	crossUserPath := fmt.Sprintf("/instance/findInstance?ID=%d", other.ID)
	assertDenied(crossUserPath, call("GET", crossUserPath, "", readonly.Token, ""))
	menuResult := call("POST", "/menu/getMenu", "{}", readonly.Token, "")
	var menu struct {
		Code int
		Data systemResponse.SysMenusResponse
	}
	if err := json.Unmarshal(menuResult.Body.Bytes(), &menu); err != nil || menuResult.Code != 200 || menu.Code != 0 {
		t.Fatalf("failed to load read-only menu: %s", menuResult.Body.String())
	}
	var menuNames []string
	for _, item := range menu.Data.Menus {
		menuNames = append(menuNames, item.Name)
	}
	if !slices.Equal(menuNames, []string{"dashboard", "instance", "workDirectories", "datasets", "models"}) {
		t.Errorf("unexpected read-only menu: %v", menuNames)
	}
	changeRole(9002)
	member := exchange("m")
	if !member.User.CanCreateInstances || !member.User.CanManageInstances || member.User.ID != readonly.User.ID || member.User.AuthorityId != 9002 || member.User.Authority.AuthorityName != "自助成员" {
		t.Fatalf("unexpected member account: %+v", member.User)
	}
	if result := call("GET", "/user/getUserInfo", "", member.Token, ""); result.Code != 200 || !strings.Contains(result.Body.String(), `"computeRole":"member"`) || !strings.Contains(result.Body.String(), `"canManageInstances":true`) {
		t.Fatalf("member grant missing after session restore: %s", result.Body)
	}
	t.Run("offline password login retains owner and grant", func(t *testing.T) {
		t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", "")
		result := call("POST", "/base/login", `{"username":"mp_admin","password":"new local password"}`, "", "")
		var envelope struct{ Data systemResponse.LoginResponse }
		if json.Unmarshal(result.Body.Bytes(), &envelope) != nil || envelope.Data.Token == "" || envelope.Data.User.ID != member.User.ID || !envelope.Data.User.CanManageInstances {
			t.Fatal("local login lost owner or membership")
		}
		if w := call("GET", "/instance/getInstanceList", "", envelope.Data.Token, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"own"`) || strings.Contains(w.Body.String(), `"name":"other"`) {
			t.Fatalf("offline owner isolation: %s", w.Body)
		}
	})
	assertRestricted(member.Token)
	checkRemoteSSH := func(t *testing.T, token string, ownerID, instanceID, foreignID uint) {
		t.Helper()
		const path = "/instance/remoteSSH?ID=%d"
		assertDenied("another owner's project", call("GET", fmt.Sprintf(path, foreignID), "", token, ""))
		w := call("GET", fmt.Sprintf(path, instanceID), "", token, "")
		var result struct {
			Code int
			Data struct {
				OwnerID, InstanceID uint
				Ready               bool
				Username, Reason    string
			}
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Code != 0 ||
			result.Data.OwnerID != ownerID || result.Data.InstanceID != instanceID || result.Data.Ready ||
			result.Data.Username != "" || result.Data.Reason == "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("expected non-cacheable Remote-SSH recovery instructions for owner, got code %d", result.Code)
		}
	}
	t.Run("Remote-SSH member", func(t *testing.T) {
		checkRemoteSSH(t, member.Token, member.User.ID, own.ID, other.ID)
	})
	t.Run("Remote-SSH local admin", func(t *testing.T) {
		checkRemoteSSH(t, localToken, local.ID, other.ID, own.ID)
	})
	checkLinkedResetDenied(t, call, localToken, member.User.ID)
	t.Run("personal SSH keys", func(t *testing.T) {
		const path = "/instance/sshKeys"
		pub, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		key, err := ssh.NewPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf("{\"publicKey\":%q}", string(ssh.MarshalAuthorizedKey(key)))
		assertDenied("legacy key", call("POST", path, body, legacyToken, ""))
		request := func(method, body string, success bool) string {
			t.Helper()
			w := call(method, path, body, member.Token, "")
			var result struct {
				Code int
				Data json.RawMessage
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || (result.Code == 0) != success {
				t.Fatalf("%s key operation failed, HTTP %d code %d", method, w.Code, result.Code)
			}
			return string(result.Data)
		}
		request("POST", "{\"publicKey\":\"invalid\"}", false)
		created := request("POST", body, true)
		request("POST", body, false)
		var row struct{ ID uint }
		if json.Unmarshal([]byte(created), &row) != nil || row.ID == 0 || !strings.Contains(request("GET", "", true), ssh.FingerprintSHA256(key)) {
			t.Fatal("missing key")
		}
		assertDenied("cross account revoke", call("DELETE", path, fmt.Sprintf("{\"id\":%d}", row.ID), localToken, ""))
		if w := call("GET", path, "", localToken, ""); w.Code != 200 || strings.Contains(w.Body.String(), ssh.FingerprintSHA256(key)) {
			t.Fatal("foreign SSH key disclosed")
		}
		request("DELETE", fmt.Sprintf("{\"id\":%d}", row.ID), true)
		if strings.Contains(request("GET", "", true), ssh.FingerprintSHA256(key)) {
			t.Fatal("key still active")
		}
		w := call("GET", "/hostSystem/audit?action=credential.revoke&result=success", "", localToken, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), fmt.Sprintf("ssh-key/%d", row.ID)) || !strings.Contains(w.Body.String(), fmt.Sprintf("\"actorId\":%d", member.User.ID)) || strings.Contains(w.Body.String(), ssh.FingerprintSHA256(key)) {
			t.Fatal("key revocation audit missing or leaked credential")
		}
	})
	keyPath := filepath.Join(t.TempDir(), "ssh.key")
	key := make([]byte, 32)
	rand.Read(key)
	if err := os.WriteFile(keyPath, key, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDAI_SSH_PASSWORD_KEY_FILE", keyPath)
	reveal := func(token string, id uint) *httptest.ResponseRecorder {
		return call("POST", "/instance/revealPassword", fmt.Sprintf(`{"id":%d}`, id), token, "")
	}
	reset := func(token string, id uint) *httptest.ResponseRecorder {
		return call("POST", "/instance/resetPassword", fmt.Sprintf("{\"id\":%d}", id), token, "")
	}
	var saved struct {
		Data struct {
			InitialSshPassword   string
			CanRevealSshPassword bool
		}
	}
	if w := reset(member.Token, own.ID); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &saved) != nil || !saved.Data.CanRevealSshPassword || saved.Data.InitialSshPassword == "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("member could not reset own password")
	}
	assertDenied("cross-owner reset", reset(member.Token, other.ID))
	changeMode := func(token string, id uint) *httptest.ResponseRecorder {
		return call("POST", resetPath, fmt.Sprintf(`{"ID":%d,"modeOnly":true,"sshAuthMode":"password"}`, id), token, "")
	}
	assertDenied("cross-owner mode change", changeMode(member.Token, other.ID))
	assertDenied("local admin cross-owner mode change", changeMode(localToken, own.ID))
	if w := changeMode(member.Token, own.ID); w.Code != 200 || !strings.Contains(w.Body.String(), `"sshAuthMode":"password"`) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("member could not switch own login mode")
	}
	if w := call("GET", "/hostSystem/audit?action=credential.mode&result=success", "", localToken, ""); w.Code != 200 || !strings.Contains(w.Body.String(), fmt.Sprintf(`"instanceId":%d`, own.ID)) || strings.Contains(w.Body.String(), saved.Data.InitialSshPassword) {
		t.Fatal("mode change audit missing or leaked credentials")
	}
	assertDenied("cross-owner reveal", reveal(member.Token, other.ID))
	assertDenied("local admin cross-owner reveal", reveal(localToken, own.ID))
	if err := EnsureMedAIReadOnlyRoles(); err != nil {
		t.Fatal(err)
	}
	router = Routers()
	member = exchange("m")
	for path, want := range map[string]int{
		"/instance/getInstanceList":                                  1,
		"/instance/getInstanceList?name=other":                       0,
		fmt.Sprintf("/instance/getInstanceList?userId=%d", local.ID): 0,
		"/instance/getInstanceList?createdAtRange[]=2000-01-01T00:00:00Z&createdAtRange[]=2099-01-01T00:00:00Z": 1,
	} {
		result := call("GET", path, "", member.Token, "")
		var page struct {
			Code int
			Data struct {
				Total int
				List  []instance.Instance
			}
		}
		if json.Unmarshal(result.Body.Bytes(), &page) != nil || result.Code != 200 || page.Code != 0 ||
			page.Data.Total != want || len(page.Data.List) != want || (want == 1 && page.Data.List[0].ID != own.ID) {
			t.Errorf("member search %s: %s", path, result.Body)
		}
	}
	identities[strings.Repeat("m", 43)]["session_version"] = 2
	fresh := exchange("m")
	if result := call("GET", "/user/getUserInfo", "", member.Token, ""); result.Code != 401 {
		t.Fatalf("obsolete membership survived account restoration: HTTP %d", result.Code)
	}
	if result := call("GET", "/user/getUserInfo", "", fresh.Token, ""); result.Code != 200 {
		t.Fatalf("stale token revoked a newer session: HTTP %d", result.Code)
	}
	member = fresh
	if w := reveal(member.Token, own.ID); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), saved.Data.InitialSshPassword) {
		t.Fatal("could not retrieve the same password after role initialization and re-login")
	}
	if w := call("GET", "/hostSystem/audit?action=credential.reveal&result=success", "", localToken, ""); w.Code != 200 || !strings.Contains(w.Body.String(), fmt.Sprintf(`"instanceId":%d`, own.ID)) || strings.Contains(w.Body.String(), saved.Data.InitialSshPassword) {
		t.Fatal("missing or unsafe password reveal audit event")
	}
	assertDenied(crossUserPath, call("GET", crossUserPath, "", member.Token, ""))
	assertDenied(listPath, call("POST", listPath, listBody, member.Token, ""))
	assertDenied(rolesPath, call("POST", rolesPath, fmt.Sprintf(`{"ID":%d,"authorityIds":[888]}`, member.User.ID), member.Token, ""))
	for _, endpoint := range []struct{ method, path string }{{"POST", rolesPath}, {"PUT", "/user/setUserInfo"}} {
		for _, ids := range []string{"null", "[]", "[9002,888]", "[777]", "[888]"} {
			actor := localToken
			if ids == "[888]" {
				actor = member.Token
			}
			body := fmt.Sprintf(`{"ID":%d,"authorityIds":%s}`, member.User.ID, ids)
			w := call(endpoint.method, endpoint.path, body, actor, "")
			var reply struct{ Code int }
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Code != 7 {
				t.Fatalf("expected role rejection %s %s, HTTP %d %s", endpoint.path, ids, w.Code, w.Body)
			}
			var saved system.SysUser
			if err := db.Preload("Authorities").First(&saved, member.User.ID).Error; err != nil {
				t.Fatal(err)
			}
			if saved.AuthorityId != 9002 || saved.ComputeRole != "member" || len(saved.Authorities) != 1 || saved.Authorities[0].AuthorityId != 9002 {
				t.Fatalf("invalid write changed member role %s %s", endpoint.path, ids)
			}
			assertDenied(listPath, call("POST", listPath, listBody, member.Token, ""))
		}
	}
	changeRole(888)
	if result := call("POST", listPath, listBody, member.Token, ""); result.Code != 401 {
		t.Fatal("old member token survived promotion")
	}
	checkAdmin := func(token string) {
		t.Helper()
		result := call("POST", listPath, listBody, token, "")
		var page struct {
			Code int
			Data struct {
				List []struct {
					ID          uint
					PulseLinked bool
					AuthorityId uint
					ComputeRole string
				}
			}
		}
		if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &page) != nil || page.Code != 0 || len(page.Data.List) != 1 {
			t.Fatalf("administrator could not list linked account: HTTP %d", result.Code)
		}
		user := page.Data.List[0]
		if user.ID != member.User.ID || !user.PulseLinked || user.AuthorityId != 888 || user.ComputeRole != "admin" {
			t.Fatalf("appointment not reflected in user list: %+v", user)
		}
	}
	checkAdmin(localToken)
	admin := exchange("m")
	checkAdmin(admin.Token)
	changeRole(888)
	checkAdmin(admin.Token)
	admin = exchange("b")
	if admin.User.ID != readonly.User.ID || admin.User.AuthorityId != 888 || admin.User.NickName != "修改后的姓名" ||
		len(admin.User.Authorities) != 1 || admin.User.Authorities[0].AuthorityId != 888 {
		t.Fatalf("SSO did not update the bound account: %+v", admin.User)
	}
	t.Run("Remote-SSH linked admin", func(t *testing.T) {
		checkRemoteSSH(t, admin.Token, admin.User.ID, own.ID, other.ID)
	})
	t.Run("instance SSH credentials", func(t *testing.T) {
		assertDenied("admin cross-owner reset", reset(admin.Token, other.ID))
		assertDenied("admin cross-owner reveal", reveal(admin.Token, other.ID))
		adminInstance := instance.Instance{UserId: ptr(int64(admin.User.ID)), Name: ptr("admin-ssh")}
		if err := db.Create(&adminInstance).Error; err != nil {
			t.Fatal(err)
		}
		testInstanceSSHCredentials(t, db, adminInstance.ID, func(method, path, body string) *httptest.ResponseRecorder {
			return call(method, path, body, admin.Token, "")
		}, func() {
			changeRole(9002)
			changeRole(888)
			admin = exchange("b")
		})
	})
	const syncPath = "/base/sso/sync-user"
	const demote = `{"sub":"medai-pulse:user:42","active":true,"compute_role":"readonly"}`
	const freeze = `{"sub":"medai-pulse:user:42","active":false,"compute_role":"readonly"}`
	const userInfo = "/user/getUserInfo"
	statusUnavailable.Store(true)
	if result := call("GET", userInfo, "", admin.Token, ""); result.Code != 200 {
		t.Fatalf("upstream status outage returned HTTP %d", result.Code)
	}
	statusUnavailable.Store(false)
	currentRole.Store("readonly")
	checkAdmin(admin.Token)
	currentRole.Store("admin")
	checkAdmin(admin.Token)
	if result := call("POST", syncPath, demote, "", "invalid"); result.Code != 403 {
		t.Errorf("unauthorized sync got HTTP %d", result.Code)
	}
	if result := call("GET", userInfo, "", admin.Token, ""); result.Code != 200 {
		t.Errorf("failed sync invalidated the admin session: HTTP %d", result.Code)
	}
	if result := call("POST", syncPath, demote, "", testSSOSecret); result.Code != 200 {
		t.Fatalf("identity sync failed: HTTP %d", result.Code)
	}
	checkAdmin(admin.Token)
	admin = exchange("c")
	checkAdmin(admin.Token)
	const quotaPath = "/instance/computeQuota"
	quota := fmt.Sprintf(`{"ownerId":%d,"limit":{"instances":12,"running":6,"cpu":24,"memoryGiB":64,"gpu":2}}`, member.User.ID)
	var savedQuota struct{ Code int }
	if w := call("PUT", quotaPath, quota, admin.Token, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &savedQuota) != nil || savedQuota.Code != 0 {
		t.Fatalf("new administrator could not assign quota: %s", w.Body)
	}
	// Hold an admin status response until the local demotion has committed.
	currentRole.Store("admin")
	statusReady, releaseStatus := make(chan struct{}), make(chan struct{})
	pauseNextStatus <- func() {
		close(statusReady)
		<-releaseStatus
	}
	inFlight := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		inFlight <- call("POST", listPath, listBody, admin.Token, "")
	}()
	select {
	case <-statusReady:
	case w := <-inFlight:
		close(releaseStatus)
		t.Fatalf("admin request finished before status check: HTTP %d %s", w.Code, w.Body)
	}
	edit := fmt.Sprintf(`{"ID":%d,"nickName":"修改后的姓名","authorityIds":[9001]}`, admin.User.ID)
	result := call("PUT", "/user/setUserInfo", edit, localToken, "")
	close(releaseStatus)
	delayed := <-inFlight
	var edited struct{ Code int }
	if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &edited) != nil || edited.Code != 0 {
		t.Fatalf("local demotion failed: HTTP %d %s", result.Code, result.Body)
	}
	if delayed.Code != http.StatusUnauthorized {
		t.Errorf("in-flight admin request after demotion: HTTP %d %s", delayed.Code, delayed.Body)
	}
	if result := call("GET", userInfo, "", admin.Token, ""); result.Code != 401 {
		t.Errorf("demoted admin session got HTTP %d", result.Code)
	}
	demoted := exchange("b")
	assertDenied(listPath, call("POST", listPath, listBody, demoted.Token, ""))
	assertDenied(quotaPath, call("PUT", quotaPath, quota, demoted.Token, ""))
	var report struct {
		Data struct {
			Accounts []struct {
				OwnerID uint
				Limit   instance.ComputeAmounts
			}
		}
	}
	w := call("GET", quotaPath, "", demoted.Token, "")
	want := instance.ComputeAmounts{Instances: 12, Running: 6, CPU: 24, MemoryGiB: 64, GPU: 2}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &report) != nil || len(report.Data.Accounts) != 1 ||
		report.Data.Accounts[0].OwnerID != member.User.ID || report.Data.Accounts[0].Limit != want {
		t.Fatalf("local role change altered personal quota: %s", w.Body)
	}
	assertRestricted(demoted.Token)
	if demoted.User.ID != admin.User.ID || demoted.User.AuthorityId != 9001 ||
		len(demoted.User.Authorities) != 1 || demoted.User.Authorities[0].AuthorityId != 9001 {
		t.Fatalf("demoted account has incorrect authority: %+v", demoted.User)
	}
	if result := call("POST", syncPath, freeze, "", testSSOSecret); result.Code != 200 {
		t.Fatalf("freeze failed: HTTP %d", result.Code)
	}
	if result := call("GET", userInfo, "", demoted.Token, ""); result.Code != 401 {
		t.Errorf("frozen user session got HTTP %d", result.Code)
	}
	reactivated := exchange("c")
	if reactivated.User.ID != admin.User.ID || reactivated.User.Enable != 1 {
		t.Fatal("reactivated SSO account did not retain its identity")
	}
	if result := call("GET", userInfo, "", demoted.Token, ""); result.Code != 401 {
		t.Errorf("reactivated account restored a previously revoked session: HTTP %d", result.Code)
	}
	if invalid := call("POST", "/base/sso/exchange", `{"code":"`+strings.Repeat("z", 43)+`"}`, "", ""); invalid.Code != 401 {
		t.Fatalf("invalid code got HTTP %d", invalid.Code)
	}
	t.Run("local suspension survives exchange and sync", func(t *testing.T) {
		if err := db.Model(&system.SysUser{}).Where("id = ?", reactivated.User.ID).Update("enable", 2).Error; err != nil {
			t.Fatal(err)
		}
		defer db.Model(&system.SysUser{}).Where("id = ?", reactivated.User.ID).Update("enable", 1)
		body := fmt.Sprintf(`{"ID":%d,"authorityIds":[888]}`, reactivated.User.ID)
		w := call("PUT", "/user/setUserInfo", body, localToken, "")
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &edited) != nil || edited.Code != 0 {
			t.Fatalf("appointment while disabled failed: %s", w.Body)
		}
		if w := call("POST", syncPath, demote, "", testSSOSecret); w.Code != 200 {
			t.Fatalf("sync: %d", w.Code)
		}
		if w := call("POST", "/base/sso/exchange", `{"code":"`+strings.Repeat("c", 43)+`"}`, "", ""); w.Code != 401 {
			t.Fatalf("local suspension lost: %d", w.Code)
		}
	})
	for index, entry := range []string{"exchange", "push", "appointment", "historical ID only"} {
		t.Run(entry, func(t *testing.T) {
			id := 100 + index
			sub := fmt.Sprintf("medai-pulse:user:%d", id)
			account := system.SysUser{UUID: uuid.New(), Username: fmt.Sprintf("old%d", id), ExternalSub: &sub, AuthorityId: 9002}
			if err := db.Create(&account).Error; err != nil {
				t.Fatal(err)
			}
			if entry != "historical ID only" {
				key := instance.SSHKey{OwnerID: account.ID, AccountUUID: account.UUID, AuthorityID: 9002, ComputeRole: "member", SessionVersion: 4, Fingerprint: account.Username}
				if err := db.Create(&key).Error; err != nil {
					t.Fatal(err)
				}
			}
			if entry == "appointment" {
				body := fmt.Sprintf(`{"ID":%d,"authorityIds":[888]}`, account.ID)
				w := call("POST", rolesPath, body, localToken, "")
				var reply struct{ Code int }
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Code != 0 {
					t.Fatalf("historical appointment failed: %s", w.Body)
				}
				stale := fmt.Sprintf(`{"sub":%q,"active":true,"compute_role":"member","session_version":3}`, sub)
				if w := call("POST", syncPath, stale, "", testSSOSecret); w.Code != 200 {
					t.Fatalf("stale sync: %d %s", w.Code, w.Body)
				}
			}
			if entry == "push" {
				for _, revision := range []int{5, 5, 3} {
					body := fmt.Sprintf(`{"sub":%q,"active":%t,"compute_role":"admin","session_version":%d}`, sub, revision == 5, revision)
					if w := call("POST", syncPath, body, "", testSSOSecret); w.Code != 200 {
						t.Fatalf("sync: %d %s", w.Code, w.Body)
					}
				}
			}
			identities[strings.Repeat("h", 43)] = map[string]any{"sub": sub, "user_id": id, "username": account.Username,
				"name": "历史账号", "compute_role": "admin", "session_version": 5, "active": true}
			if entry != "historical ID only" {
				ticket := identities[strings.Repeat("h", 43)]
				ticket["session_version"] = 3
				if w := call("POST", "/base/sso/exchange", `{"code":"`+strings.Repeat("h", 43)+`"}`, "", ""); w.Code != 401 {
					t.Fatalf("obsolete ticket accepted: %d", w.Code)
				}
				ticket["session_version"] = 5
			}
			want, role := uint(9002), "member"
			if entry == "appointment" {
				want, role = 888, "admin"
			}
			if entry == "historical ID only" {
				want, role = 9001, "readonly"
			}
			for range 2 {
				got := exchange("h").User
				if got.ID != account.ID || got.AuthorityId != want || got.ComputeRole != role {
					t.Fatalf("unexpected historical grant: %+v", got)
				}
			}
		})
	}
	t.Run("Pulse HTTP issuer", func(t *testing.T) {
		if os.Getenv("MEDAI_TEST_PULSE_ISSUER") == "" {
			t.Skip("requires the Pulse HTTP fixture")
		}
		// Pulse's first fixture account manages the lab. Give it a separate
		// local appointment before exercising both live login paths.
		identities[strings.Repeat("z", 43)] = map[string]any{
			"sub": "medai-pulse:user:1", "user_id": 1, "username": "teacher",
			"name": "实验室教师", "session_version": 1, "compute_role": "admin", "active": true,
		}
		teacher := exchange("z").User
		if teacher.AuthorityId != system.MedAIMemberAuthority {
			t.Fatal("Pulse teacher received administrative rights before local appointment")
		}
		body := fmt.Sprintf(`{"ID":%d,"authorityIds":[%d]}`, teacher.ID, system.MedAIAdminAuthority)
		w := call("POST", rolesPath, body, localToken, "")
		var reply struct{ Code int }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Code != 0 {
			t.Fatal("local administrator could not appoint the Pulse teacher")
		}
		checkPulseIssuer(t, router)
	})
}
