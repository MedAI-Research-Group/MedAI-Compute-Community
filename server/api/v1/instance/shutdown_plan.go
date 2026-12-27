package instance

import (
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"strconv"
)

func (*InstanceApi) ShutdownPlan(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	claims := utils.GetUserInfo(c)
	id, err := strconv.ParseUint(c.Query("ID"), 10, 32)
	if err != nil || id == 0 || claims == nil || !claims.IsSelfServiceMember() || claims.BaseClaims.ID == 0 {
		response.NoPermission(c)
		return
	}
	c.Set("auditID", uint(id))
	var change *instance.ShutdownChange
	if c.Request.Method == "POST" {
		change = &instance.ShutdownChange{}
		if c.ShouldBindJSON(change) != nil {
			response.FailWithMessage("请核对关机时间及计划版本", c)
			return
		}
	}
	plan, err := instance.CurrentShutdownPlan(c.Request.Context(), uint(id), claims.BaseClaims.ID, change)
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	response.OkWithData(plan, c)
}
