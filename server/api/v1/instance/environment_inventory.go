package instance

import (
	"errors"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) EnvironmentInventory(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	claims := utils.GetUserInfo(c)
	owner := utils.GetUserID(c)
	if claims == nil || owner == 0 || (!claims.IsSelfServiceMember() && claims.AuthorityId != system.MedAIAdminAuthority) {
		response.NoPermission(c)
		return
	}
	ctx := c.Request.Context()
	if !c.Request.URL.Query().Has("ID") {
		catalog, err := service.ListEnvironments(ctx, owner, claims.AuthorityId == system.MedAIAdminAuthority)
		if err != nil {
			response.FailWithMessage("无法读取本机环境，请核对容器引擎状态", c)
			return
		}
		response.OkWithData(catalog, c)
		return
	}
	if id, err := utils.ParseComputeID(c.Query("ID")); err != nil || id == 0 {
		response.NoPermission(c)
		return
	}
	inst := containerTarget(c)
	if inst == nil {
		return
	}
	report, err := service.InspectEnvironment(ctx, *inst)
	if errors.Is(err, service.ErrInventoryBusy) {
		response.FailWithMessage(err.Error(), c)
		return
	}
	if err != nil {
		response.FailWithMessage("无法读取环境，请核对实例状态、工作目录和运行身份", c)
		return
	}
	// A device switch or a new private mount may have invalidated this read.
	current := containerTarget(c)
	if current == nil {
		return
	}
	if current.ContainerId == nil || inst.ContainerId == nil || *current.ContainerId != *inst.ContainerId ||
		current.UserId == nil || inst.UserId == nil || *current.UserId != *inst.UserId ||
		current.WorkDirectoryID == nil || inst.WorkDirectoryID == nil || *current.WorkDirectoryID != *inst.WorkDirectoryID {
		response.FailWithMessage("实例关联已改变，请刷新后重试", c)
		return
	}
	response.OkWithData(report, c)
}
