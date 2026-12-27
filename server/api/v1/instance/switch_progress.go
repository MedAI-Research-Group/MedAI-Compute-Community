package instance

import (
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) SwitchProgress(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	claims := utils.GetUserInfo(c)
	if claims == nil || claims.BaseClaims.ID == 0 || !claims.IsSelfServiceMember() && claims.AuthorityId != system.MedAIAdminAuthority {
		response.NoPermission(c)
		return
	}
	id, err := utils.ParseComputeID(c.Query("ID"))
	token := c.GetHeader("X-Switch-Token")
	if err == nil && id != 0 && token != "" {
		if progress, ok := instance.ReadSwitchProgress(claims.BaseClaims.ID, id, token); ok {
			response.OkWithData(progress, c)
			return
		}
	}
	response.OkWithData(nil, c)
}
