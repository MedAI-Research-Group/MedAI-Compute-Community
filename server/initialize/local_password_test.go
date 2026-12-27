package initialize

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	systemResponse "github.com/flipped-aurora/gin-vue-admin/server/model/system/response"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/golang-jwt/jwt/v5"
)

func checkFirstPassword(t *testing.T, call func(string, string, string, string, string) *httptest.ResponseRecorder, linked systemResponse.LoginResponse) {
	t.Helper()
	const path = "/user/localPassword"
	var status struct {
		Code int
		Data struct {
			Username    string
			CanSet      bool
			HasPassword bool
		}
	}
	result := call("GET", path, "", linked.Token, "")
	if json.Unmarshal(result.Body.Bytes(), &status) != nil || status.Code != 0 || status.Data.Username != "mp_admin" || !status.Data.CanSet {
		t.Fatal("fresh SSO must show the actual available compute login")
	}
	const valid = `{"username":"mp_admin","password":"new local password"}`
	post := func(token, body string, wantSuccess bool) {
		t.Helper()
		r := call("POST", path, body, token, "")
		var reply struct{ Code *int }
		if json.Unmarshal(r.Body.Bytes(), &reply) != nil || reply.Code == nil || (*reply.Code == 0) != wantSuccess || strings.Contains(r.Body.String(), "new local password") || strings.Contains(r.Body.String(), "$2") {
			t.Fatalf("unexpected first-password response (HTTP %d, expected success %v)", r.Code, wantSuccess)
		}
	}
	post("", valid, false)
	// A valid reissued JWT with identical account grants is not a fresh exchange.
	signer := utils.NewJWT()
	claims, err := signer.ParseToken(linked.Token)
	if err != nil {
		t.Fatal(err)
	}
	claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(time.Hour))
	renewed, err := signer.CreateToken(*claims)
	if err != nil {
		t.Fatal(err)
	}
	post(renewed, valid, false)
	post(linked.Token, strings.Replace(valid, "mp_admin", "admin", 1), false)
	post(linked.Token, strings.Replace(valid, "new local password", "short", 1), false)
	post(linked.Token, strings.Replace(valid, "new local password", strings.Repeat("密", 25), 1), false)
	post(linked.Token, valid, true)
	post(linked.Token, strings.Replace(valid, "new local password", "replacement password", 1), false)
	var login struct {
		Code int
		Data systemResponse.LoginResponse
	}
	r := call("POST", "/base/login", valid, "", "")
	if json.Unmarshal(r.Body.Bytes(), &login) != nil || login.Code != 0 || login.Data.Token == "" || login.Data.User.ID != linked.User.ID {
		t.Fatal("original linked account must accept the first password")
	}
	post(login.Data.Token, valid, false)
	result = call("GET", path, "", linked.Token, "")
	if json.Unmarshal(result.Body.Bytes(), &status) != nil || status.Code != 0 || status.Data.CanSet || !status.Data.HasPassword {
		t.Fatal("setup must no longer be offered after saving")
	}
}

func checkLinkedResetDenied(t *testing.T, call func(string, string, string, string, string) *httptest.ResponseRecorder, adminToken string, linkedID uint) {
	t.Helper()
	r := call("POST", "/user/resetPassword", fmt.Sprintf(`{"ID":%d,"password":"admin replacement"}`, linkedID), adminToken, "")
	var result struct{ Code int }
	if json.Unmarshal(r.Body.Bytes(), &result) != nil || result.Code == 0 {
		t.Fatal("administrator reset must not replace a linked account password")
	}
}
