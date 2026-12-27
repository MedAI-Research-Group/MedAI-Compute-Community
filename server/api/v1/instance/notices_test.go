package instance

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestNoticesOwnerAndAdminBoundary(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	old := global.GVA_DB
	global.GVA_DB = db
	defer func() { global.GVA_DB = old }()
	if err = db.AutoMigrate(&model.Notice{}, &model.NoticeBinding{}, &model.NoticeChannel{}); err != nil {
		t.Fatal(err)
	}
	for id, msg := range map[uint]string{1: "personal", 2: "foreign"} {
		if err = instance.Notify(context.Background(), id, "queue", "same-key", msg); err != nil {
			t.Fatal(err)
		}
	}
	call := func(method, body string) string {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("claims", &request.CustomClaims{BaseClaims: request.BaseClaims{ID: 1, AuthorityId: 9002, ComputeRole: "member", SessionVersion: 1}})
		c.Request = httptest.NewRequest(method, "/instance/notices?owner=2", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		new(InstanceApi).Notices(c)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable notices")
		}
		return w.Body.String()
	}
	if got := call("GET", ""); !strings.Contains(got, "personal") || strings.Contains(got, "foreign") {
		t.Fatal(got)
	}
	if got := call("POST", `{"action":"channel","enabled":false}`); !strings.Contains(got, "没有权限") {
		t.Fatal(got)
	}
}
