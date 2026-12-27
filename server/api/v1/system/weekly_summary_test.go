package system

import (
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWeeklySummaryRequiresServiceSecret(t *testing.T) {
	t.Setenv("MEDAI_PULSE_SSO_SECRET", strings.Repeat("x", 32))
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/base/sso/weekly-summary", nil)
	new(BaseApi).WeeklySummary(c)
	if w.Code != 403 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code)
	}
}
