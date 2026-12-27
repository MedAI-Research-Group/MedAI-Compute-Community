package system

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestOutputExperimentsDistinguishesDenialFromOutage(t *testing.T) {
	secret := strings.Repeat("x", 32)
	t.Setenv("MEDAI_PULSE_SSO_SECRET", secret)
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	previous := global.GVA_DB
	global.GVA_DB = db
	t.Cleanup(func() {
		global.GVA_DB = previous
		if sqlDB, err := db.DB(); err == nil {
			sqlDB.Close()
		}
	})
	check := func(ctx context.Context, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/base/sso/output-experiments", strings.NewReader(`{"viewer":"medai-pulse:user:1","owner":"medai-pulse:user:2","workspace":"7","viewerVersion":1,"ownerVersion":1}`)).WithContext(ctx)
		c.Request.Header.Set("X-MedAI-SSO-Secret", secret)
		new(BaseApi).OutputExperiments(c)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("want %d, got %d: %s", want, w.Code, w.Body.String())
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	must(db.AutoMigrate(&system.SysUser{}))
	check(ctx, http.StatusForbidden) // Missing member.
	for _, sub := range []string{"medai-pulse:user:1", "medai-pulse:user:2"} {
		must(db.Create(&system.SysUser{UUID: uuid.New(), ExternalSub: &sub, ComputeRole: "member", AuthorityId: system.MedAIMemberAuthority, SessionVersion: 1}).Error)
	}
	check(ctx, http.StatusServiceUnavailable) // Grant table unavailable.
	must(db.AutoMigrate(&model.ExperimentGrant{}))
	check(ctx, http.StatusForbidden) // No grant.
	must(db.Create(&model.ExperimentGrant{ViewerID: 1, OwnerID: 2}).Error)
	check(ctx, http.StatusServiceUnavailable) // Training table unavailable.
	must(db.AutoMigrate(&model.TrainingRun{}))
	check(ctx, http.StatusOK)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	check(cancelled, http.StatusServiceUnavailable)
}
