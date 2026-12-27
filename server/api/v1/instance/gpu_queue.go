package instance

import (
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) GPUQueue(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	uid := utils.GetUserID(c)
	admin := utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority
	if uid == 0 {
		response.NoPermission(c)
		return
	}
	ctx := c.Request.Context()
	if c.Request.Method == "POST" {
		var req instance.QueueInput
		if c.ShouldBindJSON(&req) != nil {
			response.FailWithMessage("请核对操作和请求编号", c)
			return
		}
		switch req.Action {
		case "policy":
			c.Set("auditQueuePolicy", true)
		case "join", "book":
			c.Set("auditInstanceID", req.InstanceID)
		case "cancel", "prioritize", "claim", "update", "reschedule":
			c.Set("auditID", req.ID)
		}
		if err := instance.ChangeQueue(ctx, uid, admin, req); err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
		// Creation and idempotent retries use the persisted numeric queue ID.
		if req.Action == "join" || req.Action == "book" {
			var receipt model.QueueCommand
			if global.GVA_DB.WithContext(ctx).Select("target").Where("actor = ? AND request_id = ?", uid, req.RequestID).First(&receipt).Error == nil {
				c.Set("auditID", receipt.Target)
			}
		}
		response.Ok(c)
		return
	}
	data, err := instance.QueueStatus(instance.WithGPUBorrowing(ctx, c.Query("allowBorrow") == "true"), uid, admin)
	if err != nil {
		response.FailWithMessage("无法核实队列状态", c)
		return
	}
	response.OkWithData(data, c)
}
