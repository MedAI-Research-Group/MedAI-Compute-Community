package instance

import (
	"strconv"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (instanceApi *InstanceApi) OpenWorkspace(c *gin.Context, write bool) (*filemanager.Scope, bool) {
	id, err := strconv.ParseUint(c.Query("id"), 10, strconv.IntSize)
	if err != nil || id == 0 {
		response.FailWithMessage("请提供有效的实例 ID", c)
		return nil, false
	}
	admin := utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority
	scope, directory, err := instanceService.OpenInstanceWorkDirectory(c.Request.Context(), uint(id), utils.GetUserID(c), admin)
	if err != nil {
		respondWorkDirectoryError(c, err)
		return nil, false
	}
	return checkedWorkspace(c, scope, directory, write, admin)
}
