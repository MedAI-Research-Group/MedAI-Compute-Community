package instance

import (
	"errors"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) Environment(c *gin.Context) {
	claims := utils.GetUserInfo(c)
	owner := utils.GetUserID(c)
	if claims == nil || owner == 0 || (!claims.IsSelfServiceMember() && claims.AuthorityId != system.MedAIAdminAuthority) {
		response.NoPermission(c)
		return
	}
	c.Header("Cache-Control", "no-store")
	ctx := c.Request.Context()
	if c.Request.Method != "POST" {
		id := ""
		if c.Request.Method == "DELETE" {
			id = c.Query("snapshotId")
			if id == "" {
				response.FailWithMessage("请选择快照", c)
				return
			}
		}
		list, err := service.Snapshots(ctx, owner, id)
		if err != nil {
			response.FailWithMessage("个人快照不可用", c)
			return
		}
		response.OkWithData(list, c)
		return
	}
	inst := containerTarget(c)
	if inst == nil {
		return
	}
	if inst.UserId == nil || *inst.UserId != int64(owner) {
		response.NoPermission(c)
		return
	}
	if strings.HasSuffix(c.FullPath(), "/dependencies") {
		requirements, err := service.Dependencies(ctx, *inst)
		if err != nil {
			response.FailWithMessage("无法读取容器依赖，请核对实例状态和运行身份", c)
			return
		}
		response.OkWithData(requirements, c)
		return
	}
	s, err := service.SaveSnapshot(ctx, owner, *inst)
	reason, message := filemanager.StorageFailure(err)
	switch {
	case err == nil:
		response.OkWithData(s, c)
	case errors.Is(err, service.ErrSnapshotUnsupported):
		c.Set("auditReason", "unsupported_snapshot")
		response.FailWithMessage(service.ErrSnapshotUnsupported.Error(), c)
	case errors.Is(err, service.ErrStorageQuota):
		recordAdmissionDenial(c, err)
		response.FailWithMessage(service.ErrStorageQuota.Error(), c)
	case reason != "":
		c.Set("auditReason", reason)
		response.FailWithMessage(message, c)
	default:
		response.FailWithMessage("保存环境失败，请核对实例状态和运行身份", c)
	}
}
