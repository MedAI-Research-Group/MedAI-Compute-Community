package middleware

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

type unreadTransferBody struct{ t *testing.T }

func (b unreadTransferBody) Read([]byte) (int, error) {
	b.t.Fatal("audit read the transfer body")
	return 0, nil
}

func TestTransferAudit(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if err := db.AutoMigrate(&system.SysOperationRecord{}); err != nil {
		t.Fatal(err)
	}
	old := global.GVA_DB
	global.GVA_DB = db
	defer func() { global.GVA_DB = old }()
	path := global.GVA_CONFIG.System.RouterPrefix + "/instance/transfers"
	for _, tc := range []struct {
		method, action, want, target string
		denied                       bool
	}{
		{"POST", "approve", "transfer.approve", "transfer/17", false},
		{"POST", "sshCode", "transfer.sshCode", "transfer/17", false},
		{"PUT", "chunk", "transfer.chunk", "transfer/17", false},
		{"POST", "secret", "transfer.change", "transfer/17", false},
		{"PUT", "", "transfer.chunk", "/instance/transfers", true},
	} {
		engine := gin.New()
		engine.Handle(tc.method, path, ComputeAudit, func(c *gin.Context) {
			claims := &request.CustomClaims{}
			claims.BaseClaims.ID = 3
			c.Set("claims", claims)
			if tc.denied {
				c.AbortWithStatus(403)
				return
			}
			c.Set("transferAction", tc.action)
			c.Set("auditID", uint(17))
			c.String(200, "secret")
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, path+"?ID=42&path=secret", unreadTransferBody{t})
		engine.ServeHTTP(rec, req)
		var row system.SysOperationRecord
		if err := db.Where("request_id = ?", rec.Header().Get("X-Request-ID")).First(&row).Error; err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(row)
		if row.Action != tc.want || row.Target != tc.target || row.InstanceID != 0 || row.Body != "" || row.Resp != "" || strings.Contains(string(raw), "secret") {
			t.Errorf("unexpected transfer audit: %s", raw)
		}
	}
}
