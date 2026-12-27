package middleware

import (
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// OperationRecord keeps legacy route metadata. Never copy bodies, query
// strings, arbitrary headers or error messages into the operation log.
func OperationRecord() gin.HandlerFunc {
	return func(c *gin.Context) {
		started := time.Now()
		c.Next()
		// The outer audit middleware owns these events, including policy denials.
		if c.GetBool("computeAudit") || c.GetBool("permissionDenied") || c.Writer.Status() == 401 || c.Writer.Status() == 403 {
			return
		}
		record := system.SysOperationRecord{
			Ip: c.ClientIP(), Method: c.Request.Method, Path: c.FullPath(),
			Status: c.Writer.Status(), Latency: time.Since(started),
		}
		if claims, ok := c.Get("claims"); ok {
			record.UserID = int(claims.(*request.CustomClaims).BaseClaims.ID)
		}
		if event := c.GetString("systemDiskEvent"); event != "" {
			record.ErrorMessage = "system-disk: " + event
		}
		if err := global.GVA_DB.Create(&record).Error; err != nil {
			global.GVA_LOG.Error("create operation record error", zap.Error(err))
		}
	}
}
