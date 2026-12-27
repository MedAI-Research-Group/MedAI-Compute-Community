package middleware

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

func TestOperationRecordRedactsPasswords(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "operations.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	global.GVA_DB = db
	global.GVA_LOG = zap.NewNop()
	if err := db.AutoMigrate(&system.SysOperationRecord{}); err != nil {
		t.Fatal(err)
	}
	const payload = `{"nested":[{"sshPasswor\u0064":"secret-1","NEWPASSWORD":"secret-2"}]}`
	const response = `{"data":{"initialSshPassword":"secret-3","password":"secret-4"}}`
	router := gin.New()
	router.POST("/credential", OperationRecord(), func(c *gin.Context) {
		body, err := c.GetRawData()
		if err != nil || string(body) != payload {
			t.Error("redaction changed the request seen by the handler")
		}
		c.Data(200, "application/json", []byte(response))
	})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("POST", "/credential", strings.NewReader(payload)))
	if w.Body.String() != response {
		t.Fatal("redaction changed the actual response")
	}
	var record system.SysOperationRecord
	if err := db.First(&record).Error; err != nil {
		t.Fatal(err)
	}
	if strings.Contains(record.Body+record.Resp, "secret-") {
		t.Fatal("operation record contains plaintext password fields")
	}
}
