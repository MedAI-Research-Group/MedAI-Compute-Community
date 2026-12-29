package instance

import (
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) GPUOptions(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	claims := utils.GetUserInfo(c)
	if claims == nil || !claims.IsSelfServiceMember() && claims.AuthorityId != system.MedAIAdminAuthority {
		response.NoPermission(c)
		return
	}
	var target struct {
		InstanceID uint `form:"instanceId"`
		NodeID     uint `form:"nodeId"`
	}
	if c.ShouldBindQuery(&target) != nil {
		response.FailWithMessage("请核对选卡目标", c)
		return
	}
	options, err := instance.GPUOptions(c.Request.Context(), claims.BaseClaims.ID, claims.AuthorityId == system.MedAIAdminAuthority, target.InstanceID, target.NodeID)
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	response.OkWithData(options, c)
}

func (*InstanceApi) GPUInventory(c *gin.Context) {
	if utils.GetUserAuthorityId(c) != system.MedAIAdminAuthority {
		response.NoPermission(c)
		return
	}
	c.Header("Cache-Control", "no-store")
	if c.Request.Method == "POST" {
		var in instance.GPUOperation
		if c.ShouldBindJSON(&in) != nil {
			c.Set("auditReason", "invalid_parameters")
			response.FailWithMessage("请核对 GPU 操作参数", c)
			return
		}
		c.Set("gpuNode", in.NodeID)
		if in.ControlKey != "" {
			c.Set("gpuDevice", in.ControlKey)
		} else {
			c.Set("gpuDevice", in.UUID)
		}
		if err := instance.ChangeGPU(c.Request.Context(), utils.GetUserID(c), in); err != nil {
			c.Set("operationFailed", true)
			response.FailWithMessage(err.Error(), c)
			return
		}
		response.Ok(c)
		return
	}
	nodes, err := instance.GPUInventory(c.Request.Context())
	if err != nil {
		response.FailWithMessage("节点资源核对失败，请检查实例状态和引擎连接", c)
		return
	}
	response.OkWithData(nodes, c)
}
