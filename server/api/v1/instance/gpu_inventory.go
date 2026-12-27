package instance

import (
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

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
		c.Set("gpuDevice", in.UUID)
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
