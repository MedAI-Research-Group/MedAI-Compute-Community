package middleware

import (
	"slices"
	"strconv"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

// CasbinHandler 拦截器
func CasbinHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		waitUse, _ := utils.GetClaims(c)
		//获取请求的PATH
		path := c.Request.URL.Path
		obj := strings.TrimPrefix(path, global.GVA_CONFIG.System.RouterPrefix)
		// 获取请求方法
		act := c.Request.Method
		// 获取用户的角色
		e := utils.GetCasbin()
		if e == nil || waitUse == nil {
			c.AbortWithStatus(503)
			return
		}
		sub := strconv.Itoa(int(waitUse.AuthorityId))
		success, _ := e.Enforce(sub, obj, act)
		memberAccess := waitUse.IsSelfServiceMember() && slices.Contains(system.MemberContainerAPIs(), [2]string{act, obj})
		if !success || !(memberAccess || system.AllowsMedAIComputeAPI(waitUse.AuthorityId, act, obj)) {
			response.NoPermission(c)
			return
		}
		c.Next()
	}
}
