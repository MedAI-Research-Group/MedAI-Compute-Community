package api

import (
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/plugin/portforward/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestPrivateDatasetForwardTarget(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "forwards.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	previous := global.GVA_DB
	global.GVA_DB = db
	t.Cleanup(func() {
		global.GVA_DB = previous
		_ = sqlDB.Close()
	})
	if err := db.AutoMigrate(&instance.Instance{}); err != nil {
		t.Fatal(err)
	}
	owner := int64(12)
	private := []instance.DatasetMount{{Visibility: instance.DatasetPrivate}}
	for _, target := range []instance.Instance{{UserId: &owner, DatasetMounts: private}, {UserId: &owner, ModelMounts: private}} {
		if err := db.Create(&target).Error; err != nil {
			t.Fatal(err)
		}
		for _, userID := range []uint{11, uint(owner)} {
			context, _ := gin.CreateTestContext(httptest.NewRecorder())
			context.Request = httptest.NewRequest("POST", "/portForward/createPortForward", nil)
			context.Set("claims", &request.CustomClaims{BaseClaims: request.BaseClaims{
				ID: userID, AuthorityId: system.MedAIAdminAuthority,
			}})
			rule := model.PortForward{InstanceID: target.ID}
			allowed := authorizeForwardTarget(context, &rule)
			if allowed != (userID == uint(owner)) || (allowed && rule.OwnerID != userID) {
				t.Fatalf("admin %d, allowed = %t, rule owner = %d", userID, allowed, rule.OwnerID)
			}
		}
	}
}
