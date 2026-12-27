package integration

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
)

func TestWeeklySummaryBeforeFirstTraining(t *testing.T) {
	f := newFileFixture(t)
	secret := strings.Repeat("x", 32)
	pulse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"sub":"medai-pulse:user:93","user_id":93,"username":"student93","name":"Student","compute_role":"member","active":true,"session_version":3,"workspace_id":7}`)
	}))
	defer pulse.Close()
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", pulse.URL)
	t.Setenv("MEDAI_PULSE_SSO_SECRET", secret)
	var login struct{ User system.SysUser }
	expectFileResponse(t, f.json("POST", "/base/sso/exchange", "", map[string]string{"code": strings.Repeat("a", 43)}), 0, &login)
	read := func() *httptest.ResponseRecorder {
		return f.call("POST", "/base/sso/weekly-summary", "", "application/json", strings.NewReader(`{"sub":"medai-pulse:user:93","workspace_id":7,"session_version":3,"week_start":"2026-01-05"}`), map[string]string{"X-MedAI-SSO-Secret": secret})
	}
	var data struct{ Runs []any }
	expectFileResponse(t, read(), 0, &data)
	if data.Runs == nil || len(data.Runs) != 0 {
		t.Fatal(data)
	}
	if err := f.db.Model(&login.User).Update("pulse_disabled", true).Error; err != nil {
		t.Fatal(err)
	}
	if r := read(); r.Code != http.StatusForbidden {
		t.Fatal(r.Code)
	}
}
