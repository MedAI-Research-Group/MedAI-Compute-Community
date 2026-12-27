package instance

import (
	"context"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/service/jumpbox"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (InstanceApi) RemoteSSH(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, err := utils.ParseComputeID(c.Query("ID"))
	if err != nil || id == 0 {
		response.NoPermission(c)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()
	target, err := jumpbox.RemoteSSHProject(ctx, utils.GetUserInfo(c), id)
	if err != nil {
		response.NoPermission(c)
		return
	}
	response.OkWithData(target, c)
}
