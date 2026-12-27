package imageregistry_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	api "github.com/flipped-aurora/gin-vue-admin/server/api/v1/imageregistry"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

const digest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func registry(t *testing.T) func(uint, string, string, int) string {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	old, log := global.GVA_DB, global.GVA_LOG
	global.GVA_DB, global.GVA_LOG = db, zap.NewNop()
	t.Cleanup(func() { global.GVA_DB, global.GVA_LOG = old, log; sql, _ := db.DB(); sql.Close() })
	if err = db.AutoMigrate(&imageregistry.ImageRegistry{}); err != nil {
		t.Fatal(err)
	}
	var a api.ImageRegistryApi
	return func(role uint, action, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("claims", &request.CustomClaims{BaseClaims: request.BaseClaims{ID: 1, AuthorityId: role}})
		method := map[string]string{"create": "POST", "update": "PUT", "list": "GET", "delete": "DELETE"}[action]
		c.Request = httptest.NewRequest(method, "/imageRegistry?ID=1", strings.NewReader(body))
		map[string]gin.HandlerFunc{"create": a.CreateImageRegistry, "list": a.GetImageRegistryList, "update": a.UpdateImageRegistry, "delete": a.DeleteImageRegistry}[action](c)
		var result struct{ Code int }
		if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Code != want {
			t.Fatalf("%s got %s, want code %d", action, w.Body.String(), want)
		}
		return w.Body.String()
	}
}

const draft = `{"name":"training","supportMemorySplit":false,"address":"` + digest + `","verification":{"status":"passed"}`

func TestTrainingNeedsIndependentReport(t *testing.T) {
	t.Setenv("MEDAI_IMAGE_REPORT_DIR", t.TempDir())
	call := registry(t)
	call(system.MedAIAdminAuthority, "create", draft+`,"isOnShelf":true}`, 7)
	call(system.MedAIAdminAuthority, "create", draft+`,"isOnShelf":false}`, 0)
	got := call(system.MedAIAdminAuthority, "list", "", 0)
	if !strings.Contains(got, `"status":"unverified"`) || strings.Contains(got, "passed") {
		t.Fatal(got)
	}
}

func TestTrainingMemberCannotManage(t *testing.T) {
	call := registry(t)
	body := draft + `,"isOnShelf":false}`
	call(system.MedAIMemberAuthority, "create", body, 7)
	call(system.MedAIAdminAuthority, "create", body, 0)
	call(system.MedAIMemberAuthority, "update", draft+`,"ID":1,"isOnShelf":false}`, 7)
	call(system.MedAIMemberAuthority, "delete", "", 7)
	call(system.MedAIAdminAuthority, "update", draft+`,"ID":1,"isOnShelf":true}`, 7)
	call(system.MedAIAdminAuthority, "update", strings.Replace(draft, digest, "medai/python:3.12-slim", 1)+`,"ID":1,"isOnShelf":false}`, 7)
}

func TestTrainingPublishAndRecheck(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MEDAI_IMAGE_REPORT_DIR", dir)
	call := registry(t)
	const evidence = `{"digest":"` + digest + `","nodeId":2,"python":"3.11.10","cuda":"12.4","pytorch":"2.5.1+cu124","monai":"1.4.0","checkedAt":"2026-01-01T00:00:00Z","status":"passed"}`
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(dir, digest[7:]+".json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const admin = system.MedAIAdminAuthority
	write(strings.Replace(evidence, digest, "sha256:wrong", 1))
	call(admin, "create", draft+`,"isOnShelf":true}`, 7)
	write(evidence)
	call(admin, "create", draft+`,"isOnShelf":true}`, 0)
	if got := call(admin, "list", "", 0); !strings.Contains(got, `"monai":"1.4.0"`) || !strings.Contains(got, `"status":"passed"`) {
		t.Fatal(got)
	}
	write(`{"digest":"` + digest + `","status":"failed","reason":"CUDA import","checkedAt":"2026-01-02T00:00:00Z"}`)
	if got := call(admin, "list", "", 0); !strings.Contains(got, "CUDA import") || strings.Contains(got, "passed") {
		t.Fatal(got)
	}
	call(admin, "update", draft+`,"ID":1,"isOnShelf":false}`, 0)
	call(admin, "update", draft+`,"ID":1,"isOnShelf":true}`, 7)
}
