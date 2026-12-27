package instance

import (
	"net/http"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) GPUSharing(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	actor := utils.GetUserID(c)
	admin := utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority
	if actor == 0 || (!admin && (c.Request.Method != http.MethodGet || !utils.GetUserInfo(c).IsSelfServiceMember())) {
		response.NoPermission(c)
		return
	}
	if c.Request.Method == http.MethodPost {
		var in instance.GPUSharingInput
		if c.ShouldBindJSON(&in) != nil {
			response.FailWithMessage("请核对节点和显卡归属", c)
			return
		}
		data, err := instance.ChangeGPUSharing(c.Request.Context(), actor, in)
		if err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
		response.OkWithData(data, c)
		return
	}
	data, err := instance.GPUSharing(c.Request.Context(), actor, admin)
	if err != nil {
		response.FailWithMessage("无法核对显卡归属，请稍后重试", c)
		return
	}
	response.OkWithData(data, c)
}
