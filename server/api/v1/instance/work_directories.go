package instance

import (
	"errors"
	"strconv"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

func (a *InstanceApi) ListWorkDirectories(c *gin.Context) {
	admin := utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority && c.Query("mine") != "true"
	list, err := instance.ListWorkDirectories(c.Request.Context(), utils.GetUserID(c), admin)
	if err != nil {
		respondWorkDirectoryError(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	response.OkWithData(list, c)
}

func (a *InstanceApi) OpenWorkDirectoryFiles(c *gin.Context, write bool) (*filemanager.Scope, bool) {
	admin := utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority
	id, err := strconv.ParseUint(c.Query("id"), 10, strconv.IntSize)
	if err != nil || id == 0 {
		response.FailWithMessage("请提供有效的工作目录 ID", c)
		return nil, false
	}
	scope, err := instance.OpenWorkDirectory(c.Request.Context(), uint(id), utils.GetUserID(c), admin)
	if err != nil {
		respondWorkDirectoryError(c, err)
		return nil, false
	}
	return checkedWorkspace(c, scope, uint(id), write, admin)
}

func checkedWorkspace(c *gin.Context, scope *filemanager.Scope, directory uint, write, admin bool) (*filemanager.Scope, bool) {
	c.Set("workspaceDirectoryID", directory)
	claims := utils.GetUserInfo(c)
	member := claims != nil && claims.IsSelfServiceMember()
	// Cleanup requires a verified personal identity even when quota is offline.
	writable := admin || (member && scope.PersonalOwner() != 0)
	if write && !admin && !member {
		scope.Close()
		response.NoPermission(c)
		return nil, false
	}
	if write && (c.Request.Method != "DELETE" || !writable) {
		if err := instance.RequireWorkspaceWrite(c.Request.Context(), scope, admin); err != nil {
			scope.Close()
			c.Set("auditReason", "storage_quota_unavailable")
			response.FailWithMessage(err.Error(), c)
			return nil, false
		}
	}
	c.Header("Cache-Control", "private, no-store")
	return scope, writable
}

func (a *InstanceApi) AssignWorkDirectory(c *gin.Context) {
	if !requireWorkDirectoryAdmin(c) {
		return
	}
	var input struct {
		ID      uint `json:"id" binding:"required"`
		OwnerID uint `json:"ownerId" binding:"required"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		response.FailWithMessage("请选择工作目录和归属账号", c)
		return
	}
	c.Set("auditID", input.ID)
	if err := instance.AssignWorkDirectory(c.Request.Context(), input.ID, input.OwnerID); err != nil {
		respondWorkDirectoryError(c, err)
		return
	}
	response.OkWithMessage("目录归属已更新", c)
}

func (a *InstanceApi) CopyWorkDirectory(c *gin.Context) {
	if !requireWorkDirectoryAdmin(c) {
		return
	}
	var input struct {
		ID   uint   `json:"id" binding:"required"`
		Name string `json:"name" binding:"required"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		response.FailWithMessage("请选择工作目录并填写副本名称", c)
		return
	}
	c.Set("auditID", input.ID)
	job, err := instance.QueueWorkDirectoryCopy(c.Request.Context(), input.ID, utils.GetUserID(c), input.Name)
	if err != nil {
		respondWorkDirectoryError(c, err)
		return
	}
	response.OkWithDetailed(job, "复制任务已提交", c)
}

func (a *InstanceApi) ListWorkDirectoryCopies(c *gin.Context) {
	if !requireWorkDirectoryAdmin(c) {
		return
	}
	jobs, err := instance.ListWorkDirectoryCopies(c.Request.Context())
	if err != nil {
		respondWorkDirectoryError(c, err)
		return
	}
	response.OkWithData(jobs, c)
}

func (a *InstanceApi) DeleteWorkDirectory(c *gin.Context) {
	if !requireWorkDirectoryAdmin(c) {
		return
	}
	var input struct {
		ID      uint   `json:"id" binding:"required"`
		Name    string `json:"name" binding:"required"`
		OwnerID *uint  `json:"ownerId"`
		Confirm bool   `json:"confirm"`
	}
	if err := c.ShouldBindJSON(&input); err != nil || !input.Confirm {
		response.FailWithMessage("请核对工作目录信息并确认永久删除", c)
		return
	}
	c.Set("auditID", input.ID)
	if err := instance.DeleteWorkDirectory(c.Request.Context(), input.ID, input.Name, input.OwnerID); err != nil {
		respondWorkDirectoryError(c, err)
		return
	}
	response.OkWithMessage("工作目录已永久删除", c)
}

func requireWorkDirectoryAdmin(c *gin.Context) bool {
	if utils.GetUserAuthorityId(c) != system.MedAIAdminAuthority {
		response.NoPermission(c)
		return false
	}
	return true
}

func respondWorkDirectoryError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, instance.ErrWorkDirectoryAccess):
		response.NoPermission(c)
	case errors.Is(err, gorm.ErrRecordNotFound):
		response.FailWithMessage("工作目录不存在", c)
	case errors.Is(err, instance.ErrWorkDirectoryUnavailable):
		response.FailWithMessage(instance.ErrWorkDirectoryUnavailable.Error(), c)
	case errors.Is(err, instance.ErrWorkDirectoryInUse), errors.Is(err, instance.ErrWorkDirectoryCopying),
		errors.Is(err, instance.ErrWorkDirectoryChanged), errors.Is(err, instance.ErrWorkDirectoryOwner),
		errors.Is(err, instance.ErrWorkDirectoryName), errors.Is(err, instance.ErrWorkDirectoryNameTaken):
		response.FailWithMessage(err.Error(), c)
	default:
		global.GVA_LOG.Warn("工作目录操作失败", zap.Error(err))
		response.FailWithMessage("工作目录操作失败，请检查目录和存储状态", c)
	}
}
