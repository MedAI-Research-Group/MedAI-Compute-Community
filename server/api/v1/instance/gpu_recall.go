package instance

import (
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) GPURecall(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	claims := utils.GetUserInfo(c)
	if !claims.IsSelfServiceMember() || claims.BaseClaims.ID == 0 {
		response.NoPermission(c)
		return
	}
	var input instance.GPURecallInput
	if c.ShouldBindJSON(&input) != nil {
		response.FailWithMessage("请核对要收回的显卡", c)
		return
	}
	data, err := instance.RecallGPU(c.Request.Context(), claims.BaseClaims.ID, input)
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	response.OkWithData(data, c)
}
