package instance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	instanceReq "github.com/flipped-aurora/gin-vue-admin/server/model/instance/request"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	instanceServicePkg "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/jumpbox"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

type InstanceApi struct{}

var creationID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$")

func recordAdmissionDenial(c *gin.Context, err error) {
	switch {
	case errors.Is(err, instanceServicePkg.ErrDatasetPermission):
		c.Set("auditReason", "invalid_parameters")
	case errors.Is(err, instanceServicePkg.ErrStorageQuota):
		c.Set("auditReason", "storage_quota_unavailable")
	case errors.Is(err, instanceServicePkg.ErrQuota):
		c.Set("auditReason", "quota_exceeded")
	case errors.Is(err, instanceServicePkg.ErrNodeCapacity):
		c.Set("auditReason", "node_capacity")
	}
}

type sshCredentials struct {
	ID                   uint   `json:"id"`
	SSHAuthMode          string `json:"sshAuthMode"`
	SSHUsername          string `json:"sshUsername"`
	SSHCommand           string `json:"sshCommand"`
	InitialSshPassword   string `json:"initialSshPassword"`
	HasSshPassword       bool   `json:"hasSshPassword"`
	CanRevealSshPassword bool   `json:"canRevealSshPassword"`
}

func instanceSSHCredentials(c *gin.Context, id uint, mode string, password instanceServicePkg.SSHPassword) sshCredentials {
	username, command := jumpbox.DirectCommand(id)
	c.Header("Cache-Control", "no-store")
	return sshCredentials{id, mode, username, command, password.InitialPassword(), password.InitialPassword() != "", password.CanReveal()}
}

func prepareSSHPassword(c *gin.Context, provided string) (instanceServicePkg.SSHPassword, bool) {
	password, err := instanceServicePkg.PrepareSSHPassword(provided)
	if errors.Is(err, utils.ErrInstancePasswordPolicy) {
		c.Set("auditReason", "invalid_password")
		response.FailWithMessage(err.Error(), c)
	} else if err != nil {
		global.GVA_LOG.Error("生成 SSH 凭据失败", zap.Error(err))
		response.FailWithMessage("生成 SSH 凭据失败", c)
	}
	return password, err == nil
}

func requireInstanceOwner(c *gin.Context, id string) bool {
	claims := utils.GetUserInfo(c)
	if claims != nil && claims.AuthorityId == system.MedAIAdminAuthority {
		return true
	}
	if !claims.IsSelfServiceMember() || claims.BaseClaims.ID == 0 {
		response.NoPermission(c)
		return false
	}
	inst, err := instanceService.GetInstance(c.Request.Context(), id)
	if err == nil && inst.UserId != nil && *inst.UserId == int64(utils.GetUserID(c)) {
		return true
	}
	response.NoPermission(c)
	return false
}

func containerTarget(c *gin.Context) *instanceModel.Instance {
	claims, err := utils.GetClaims(c)
	if err == nil && (claims.IsSelfServiceMember() || claims.AuthorityId == system.MedAIAdminAuthority) {
		inst, err := instanceService.GetInstance(c.Request.Context(), c.Query("ID"))
		if err == nil && inst.Instance.CanReadContainer(claims.BaseClaims.ID, claims.AuthorityId == system.MedAIAdminAuthority) {
			return &inst.Instance
		}
	}
	response.NoPermission(c)
	return nil
}

// CreateInstance 创建实例管理
// @Tags Instance
// @Summary 创建实例管理
// @Security ApiKeyAuth
// @Accept application/json
// @Produce application/json
// @Param data body instanceModel.Instance true "创建实例管理"
// @Success 200 {object} response.Response{msg=string} "创建成功"
// @Router /instance/createInstance [post]
func (instanceApi *InstanceApi) CreateInstance(c *gin.Context) {
	claims, _ := utils.GetClaims(c)
	member := claims.IsSelfServiceMember()
	if claims == nil || claims.BaseClaims.ID == 0 || (!member && claims.AuthorityId != system.MedAIAdminAuthority) || (member && c.Request.URL.RawQuery != "") {
		response.NoPermission(c)
		return
	}
	ctx := c.Request.Context()
	var request struct {
		Name     *string `json:"name"`
		ImageId  *int64  `json:"imageId"`
		NodeId   *int64  `json:"nodeId"`
		SpecId   *int64  `json:"specId"`
		SpecMode string  `json:"specMode"`
		instanceModel.CustomSpec
		Remark            *string                   `json:"remark"`
		ModelVersionIDs   []uint                    `json:"modelVersionIds"`
		MountedDatasets   []string                  `json:"mountedDatasets"`
		BorrowToken       string                    `json:"borrowToken"`
		GPUChoices        []instanceModel.GPUChoice `json:"gpuChoices"`
		AllowBorrow       bool                      `json:"allowBorrow"`
		SnapshotID        string                    `json:"snapshotId"`
		WorkDirectoryID   *uint                     `json:"workDirectoryId"`
		CreationRequestID string                    `json:"creationRequestId"`
		SSHPassword       string                    `json:"sshPassword"`
		SSHAuthMode       string                    `json:"sshAuthMode"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10))
	if member {
		decoder.DisallowUnknownFields()
	}
	err := decoder.Decode(&request)
	if request.SnapshotID != "" {
		c.Set("snapshotRestore", true)
	}
	c.Set("auditMounts", request.MountedDatasets)
	c.Set("auditModelVersions", request.ModelVersionIDs)
	if request.WorkDirectoryID != nil {
		c.Set("auditDirectory", *request.WorkDirectoryID)
	}
	if member && err == nil && !creationID.MatchString(request.CreationRequestID) {
		c.Set("auditReason", "invalid_parameters")
		response.FailWithMessage("创建请求标识无效，请刷新后重试", c)
		return
	}
	if err != nil || decoder.Decode(new(any)) != io.EOF || len(request.CreationRequestID) > 64 ||
		(request.WorkDirectoryID != nil && *request.WorkDirectoryID == 0) || request.Name == nil || strings.TrimSpace(*request.Name) == "" || request.ImageId == nil || *request.ImageId <= 0 ||
		request.NodeId == nil || *request.NodeId <= 0 || (request.SpecId != nil && *request.SpecId <= 0) {
		c.Set("auditReason", "invalid_parameters")
		response.FailWithMessage("创建参数无效，请检查名称、镜像、规格和节点", c)
		return
	}
	if request.SSHAuthMode != "" && !instanceModel.ValidSSHAuthMode(request.SSHAuthMode) {
		c.Set("auditReason", "invalid_parameters")
		response.FailWithMessage(instanceServicePkg.ErrSSHAuthMode.Error(), c)
		return
	}
	var password instanceServicePkg.SSHPassword
	if request.SSHAuthMode != instanceModel.SSHAuthKey {
		var ok bool
		password, ok = prepareSSHPassword(c, request.SSHPassword)
		if !ok {
			return
		}
	} else if request.SSHPassword != "" {
		c.Set("auditReason", "invalid_parameters")
		response.FailWithMessage("仅公钥登录无需设置密码", c)
		return
	}
	userID := int64(claims.BaseClaims.ID)
	inst := instanceModel.Instance{
		WorkDirectoryID:   request.WorkDirectoryID,
		SshAuthMode:       request.SSHAuthMode,
		CreationRequestID: request.CreationRequestID, Name: request.Name, ImageId: request.ImageId, SpecId: request.SpecId,
		NodeId: request.NodeId, Remark: request.Remark, UserId: &userID,
		SpecMode: request.SpecMode, CustomSpec: request.CustomSpec, MountedDatasets: request.MountedDatasets, ModelVersionIDs: request.ModelVersionIDs,
	}

	ctx = instanceServicePkg.WithGPUChoices(ctx, request.GPUChoices)
	err = instanceService.CreateInstance(instanceServicePkg.WithBorrowConfirmation(ctx, request.AllowBorrow, claims.BaseClaims.ID, request.BorrowToken), &inst, password, request.SnapshotID)
	c.Set("auditID", inst.ID)
	if err != nil {
		recordAdmissionDenial(c, err)
		recordDiskDenial(c, err)
		if errors.Is(err, instanceServicePkg.ErrWorkDirectoryUnavailable) || errors.Is(err, instanceServicePkg.ErrDirectoryOccupied) {
			c.Set("auditReason", "directory_unavailable")
		}
		global.GVA_LOG.Error("创建失败!", zap.Error(err))
		if reason, message := filemanager.StorageFailure(err); reason != "" {
			c.Set("auditReason", reason)
			response.FailWithMessage(message, c)
			return
		}
		response.FailWithMessage("创建失败:"+err.Error(), c)
		return
	}
	response.OkWithDetailed(struct {
		sshCredentials
		Name          *string `json:"name"`
		ContainerName *string `json:"containerName"`
	}{instanceSSHCredentials(c, inst.ID, inst.SshAuthMode, password), inst.Name, inst.ContainerName}, "创建成功", c)
}

func (instanceApi *InstanceApi) RevealPassword(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !utils.GetUserInfo(c).CanManageSSH() {
		response.NoPermission(c)
		return
	}
	var request struct {
		ID uint `json:"id" binding:"required"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		response.FailWithMessage("请提供有效的实例 ID", c)
		return
	}
	c.Set("auditID", request.ID)
	password, err := instanceService.RevealSSHPassword(c.Request.Context(), request.ID, utils.GetUserID(c))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.NoPermission(c)
		return
	}
	if err != nil {
		response.FailWithMessage("暂时无法查看容器密码，请联系管理员", c)
		return
	}
	response.OkWithData(gin.H{"sshPassword": password}, c)
}

func (instanceApi *InstanceApi) ResetPassword(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !utils.GetUserInfo(c).CanManageSSH() {
		response.NoPermission(c)
		return
	}
	var request struct {
		ID          uint   `json:"id" binding:"required"`
		SSHPassword string `json:"sshPassword"`
		SSHAuthMode string `json:"sshAuthMode"`
		ModeOnly    bool   `json:"modeOnly"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		c.Set("auditReason", "invalid_parameters")
		response.FailWithMessage("请提供有效的实例 ID 和 SSH 参数", c)
		return
	}
	c.Set("auditID", request.ID)
	c.Set("sshModeOnly", request.ModeOnly)
	if (request.ModeOnly && request.SSHPassword != "") ||
		((request.ModeOnly || request.SSHAuthMode != "") && !instanceModel.ValidSSHAuthMode(request.SSHAuthMode)) {
		c.Set("auditReason", "invalid_parameters")
		response.FailWithMessage("请检查 SSH 登录方式和密码参数", c)
		return
	}
	var password *instanceServicePkg.SSHPassword
	if !request.ModeOnly {
		prepared, ok := prepareSSHPassword(c, request.SSHPassword)
		if !ok {
			return
		}
		password = &prepared
	}
	mode, err := instanceService.UpdateSSHCredentials(c.Request.Context(), request.ID, utils.GetUserID(c), request.SSHAuthMode, password)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.NoPermission(c)
		return
	}
	if errors.Is(err, instanceServicePkg.ErrSSHPasswordRequired) {
		c.Set("auditReason", "invalid_parameters")
		response.FailWithMessage(err.Error(), c)
		return
	}
	if err != nil {
		global.GVA_LOG.Error("更新 SSH 登录设置失败", zap.Error(err))
		response.FailWithMessage("更新 SSH 登录设置失败", c)
		return
	}
	if request.ModeOnly {
		response.OkWithDetailed(gin.H{"id": request.ID, "sshAuthMode": mode}, "SSH 登录方式已更新", c)
		return
	}
	response.OkWithDetailed(instanceSSHCredentials(c, request.ID, mode, *password), "SSH 密码已重置", c)
}

// DeleteInstance 删除实例管理
// @Tags Instance
// @Summary 删除实例管理
// @Security ApiKeyAuth
// @Accept application/json
// @Produce application/json
// @Param data body instanceModel.Instance true "删除实例管理"
// @Success 200 {object} response.Response{msg=string} "删除成功"
// @Router /instance/deleteInstance [delete]
func (instanceApi *InstanceApi) DeleteInstance(c *gin.Context) {
	// 创建业务用Context
	ctx := c.Request.Context()

	ID := c.Query("ID")
	if ID == "" {
		response.FailWithMessage("实例ID不能为空", c)
		return
	}

	if !requireInstanceOwner(c, ID) {
		return
	}
	// 获取当前用户ID和角色ID
	userID := utils.GetUserID(c)
	authorityId := utils.GetUserAuthorityId(c)
	// 判断是否是管理员（管理员的AuthorityId通常是888）
	isAdmin := authorityId == 888

	err := instanceService.DeleteInstance(ctx, ID, userID, isAdmin)
	if err != nil {
		global.GVA_LOG.Error("删除失败!", zap.Error(err))
		response.FailWithMessage("删除失败:"+err.Error(), c)
		return
	}
	response.OkWithMessage("删除成功", c)
}

// DeleteInstanceByIds 批量删除实例管理
// @Tags Instance
// @Summary 批量删除实例管理
// @Security ApiKeyAuth
// @Accept application/json
// @Produce application/json
// @Success 200 {object} response.Response{msg=string} "批量删除成功"
// @Router /instance/deleteInstanceByIds [delete]
func (instanceApi *InstanceApi) DeleteInstanceByIds(c *gin.Context) {
	isAdmin := utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority
	if !isAdmin {
		response.NoPermission(c)
		return
	}
	ctx := c.Request.Context()
	IDs := c.QueryArray("IDs[]")
	if len(IDs) == 0 {
		response.FailWithMessage("请选择要删除的实例", c)
		return
	}

	for _, id := range IDs {
		if !requireInstanceOwner(c, id) {
			return
		}
	}
	deleted, err := instanceService.DeleteInstanceByIds(ctx, IDs, utils.GetUserID(c), isAdmin)
	c.Set("auditDeleted", deleted)
	if err != nil {
		global.GVA_LOG.Error("批量删除失败!", zap.Error(err))
		response.FailWithMessage("批量删除失败:"+err.Error(), c)
		return
	}
	response.OkWithMessage("批量删除成功", c)
}

// UpdateInstance 更新实例管理
// @Tags Instance
// @Summary 更新实例管理
// @Security ApiKeyAuth
// @Accept application/json
// @Produce application/json
// @Param data body instanceModel.Instance true "更新实例管理"
// @Success 200 {object} response.Response{msg=string} "更新成功"
// @Router /instance/updateInstance [put]
func (instanceApi *InstanceApi) UpdateInstance(c *gin.Context) {
	// 从ctx获取标准context进行业务行为
	ctx := c.Request.Context()

	var inst instanceModel.Instance
	err := c.ShouldBindJSON(&inst)
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	c.Set("auditID", inst.ID)
	err = instanceService.UpdateInstance(ctx, inst)
	if err != nil {
		global.GVA_LOG.Error("更新失败!", zap.Error(err))
		response.FailWithMessage("更新失败:"+err.Error(), c)
		return
	}
	response.OkWithMessage("更新成功", c)
}

// FindInstance 用id查询实例管理
// @Tags Instance
// @Summary 用id查询实例管理
// @Security ApiKeyAuth
// @Accept application/json
// @Produce application/json
// @Param ID query uint true "用id查询实例管理"
// @Success 200 {object} response.Response{data=instanceModel.Instance,msg=string} "查询成功"
// @Router /instance/findInstance [get]
func (instanceApi *InstanceApi) FindInstance(c *gin.Context) {
	// 创建业务用Context
	ctx := c.Request.Context()

	ID := c.Query("ID")
	reinstance, err := instanceService.GetInstance(ctx, ID)
	if utils.GetUserAuthorityId(c) != 888 &&
		(err != nil || reinstance.UserId == nil || *reinstance.UserId != int64(utils.GetUserID(c))) {
		response.NoPermission(c)
		return
	}
	if err != nil {
		global.GVA_LOG.Error("查询失败!", zap.Error(err))
		response.FailWithMessage("查询失败:"+err.Error(), c)
		return
	}
	reinstance.ShowDatasetsTo(utils.GetUserID(c))
	response.OkWithData(reinstance, c)
}

// GetInstanceList 分页获取实例管理列表
// @Tags Instance
// @Summary 分页获取实例管理列表
// @Security ApiKeyAuth
// @Accept application/json
// @Produce application/json
// @Param data query instanceReq.InstanceSearch true "分页获取实例管理列表"
// @Success 200 {object} response.Response{data=response.PageResult,msg=string} "获取成功"
// @Router /instance/getInstanceList [get]
func (instanceApi *InstanceApi) GetInstanceList(c *gin.Context) {
	// 创建业务用Context
	ctx := c.Request.Context()

	var pageInfo instanceReq.InstanceSearch
	err := c.ShouldBindQuery(&pageInfo)
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	// 获取当前用户ID和角色ID
	userID := utils.GetUserID(c)
	authorityId := utils.GetUserAuthorityId(c)
	// 个人视图在分页和统计前按登录账号限制实例及工作目录。
	isAdmin := authorityId == system.MedAIAdminAuthority && c.Query("mine") != "true"

	if authorityId != system.MedAIAdminAuthority {
		// Preserve an explicit owner constraint in addition to the authenticated user's scope.
		pageInfo = instanceReq.InstanceSearch{
			Name: pageInfo.Name, ContainerStatus: pageInfo.ContainerStatus,
			UserId: pageInfo.UserId, PageInfo: pageInfo.PageInfo,
		}
	}
	list, total, err := instanceService.GetInstanceInfoList(ctx, pageInfo, userID, isAdmin)
	if err != nil {
		global.GVA_LOG.Error("获取失败!", zap.Error(err))
		response.FailWithMessage("获取失败:"+err.Error(), c)
		return
	}
	for i := range list {
		list[i].ShowDatasetsTo(userID)
	}
	response.OkWithDetailed(response.PageResult{
		List:     list,
		Total:    total,
		Page:     pageInfo.Page,
		PageSize: pageInfo.PageSize,
	}, "获取成功", c)
}

// GetInstanceDataSource 获取Instance的数据源
// @Tags Instance
// @Summary 获取Instance的数据源
// @Accept application/json
// @Produce application/json
// @Success 200 {object} response.Response{data=object,msg=string} "查询成功"
// @Router /instance/getInstanceDataSource [get]
func (instanceApi *InstanceApi) GetInstanceDataSource(c *gin.Context) {
	// 创建业务用Context
	ctx := c.Request.Context()

	// 此接口为获取数据源定义的数据
	dataSource, err := instanceService.GetInstanceDataSource(ctx, utils.GetUserID(c), utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority)
	if err != nil {
		global.GVA_LOG.Error("查询失败!", zap.Error(err))
		response.FailWithMessage("查询失败:"+err.Error(), c)
		return
	}
	response.OkWithData(dataSource, c)
}

// GetInstancePublic 不需要鉴权的实例管理接口
// @Tags Instance
// @Summary 不需要鉴权的实例管理接口
// @Accept application/json
// @Produce application/json
// @Success 200 {object} response.Response{data=object,msg=string} "获取成功"
// @Router /instance/getInstancePublic [get]
func (instanceApi *InstanceApi) GetInstancePublic(c *gin.Context) {
	// 创建业务用Context
	ctx := c.Request.Context()

	// 此接口不需要鉴权
	// 示例为返回了一个固定的消息接口，一般本接口用于C端服务，需要自己实现业务逻辑
	instanceService.GetInstancePublic(ctx)
	response.OkWithDetailed(gin.H{
		"info": "不需要鉴权的实例管理接口信息",
	}, "获取成功", c)
}

// SpecCapacity reports physical headroom only. It neither admits nor reserves an instance.
func (*InstanceApi) SpecCapacity(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if utils.GetUserAuthorityId(c) != system.MedAIAdminAuthority {
		response.NoPermission(c)
		return
	}
	var query struct {
		SpecID int64 `form:"specId" binding:"required,gt=0"`
	}
	if err := c.ShouldBindQuery(&query); err != nil {
		response.FailWithMessage("请选择有效的规格", c)
		return
	}
	nodes, err := instanceService.SpecCapacity(c.Request.Context(), query.SpecID)
	if err != nil {
		response.FailWithMessage("无法核对节点容量，请确认规格已上架并检查节点状态", c)
		return
	}
	response.OkWithData(nodes, c)
}

// GetAvailableNodes 根据产品规格获取可用的算力节点
// @Tags Instance
// @Summary 根据产品规格获取可用的算力节点
// @Security ApiKeyAuth
// @Accept application/json
// @Produce application/json
// @Param specId query int false "预设规格ID"
// @Param mode query string false "规格模式 preset 或 custom"
// @Success 200 {object} response.Response{data=object,msg=string} "查询成功"
// @Router /instance/getAvailableNodes [get]
func (instanceApi *InstanceApi) GetAvailableNodes(c *gin.Context) {
	ctx := c.Request.Context()

	var requested struct {
		SpecId *int64 `form:"specId"`
		Mode   string `form:"mode"`
		instanceModel.CustomSpec
	}
	if err := c.ShouldBindQuery(&requested); err != nil {
		response.FailWithMessage("配置规格参数无效", c)
		return
	}

	meta := instanceServicePkg.SchedulingRequestMeta{
		Explain:  c.Query("explain") == "true",
		Region:   c.Query("region"),
		ISP:      c.Query("isp"),
		UserHash: c.Query("userHash"),
	}
	owner := int64(utils.GetUserID(c))
	nodes, err := instanceService.GetAvailableNodes(instanceServicePkg.WithGPUBorrowing(ctx, c.Query("allowBorrow") == "true"), instanceModel.Instance{
		UserId: &owner,
		SpecId: requested.SpecId, SpecMode: requested.Mode, CustomSpec: requested.CustomSpec,
	}, meta)
	if err != nil {
		recordAdmissionDenial(c, err)
		global.GVA_LOG.Error("查询可用节点失败!", zap.Error(err))
		response.FailWithMessage("查询可用节点失败:"+err.Error(), c)
		return
	}
	response.OkWithData(nodes, c)
}

func powerChoices(c *gin.Context) ([]instanceModel.GPUChoice, bool) {
	raw, supplied := c.GetQuery("gpuChoices")
	if !supplied {
		return nil, true
	}
	var choices []instanceModel.GPUChoice
	if json.Unmarshal([]byte(raw), &choices) != nil || len(choices) == 0 {
		response.FailWithMessage("请重新选择显卡", c)
		return nil, false
	}
	return choices, true
}

func previewPower(c *gin.Context, ctx context.Context, id, action string, actor uint) {
	plan, err := instanceService.PreviewPower(ctx, id, action, actor)
	if errors.Is(err, instanceServicePkg.ErrGPUShortage) {
		response.FailWithDetailed(gin.H{"gpuShortage": true}, err.Error(), c)
		return
	}
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	response.OkWithData(plan, c)
}

// StartContainer 启动容器
// @Tags Instance
// @Summary 启动容器
// @Security ApiKeyAuth
// @Accept application/json
// @Produce application/json
// @Param ID query string true "实例ID"
// @Success 200 {object} response.Response{msg=string} "启动成功"
// @Router /instance/startContainer [post]
func (instanceApi *InstanceApi) StartContainer(c *gin.Context) {
	ctx := c.Request.Context()
	ID := c.Query("ID")
	if ID == "" {
		response.FailWithMessage("实例ID不能为空", c)
		return
	}
	if !requireInstanceOwner(c, ID) {
		return
	}
	actor := utils.GetUserID(c)
	choices, ok := powerChoices(c)
	if !ok {
		return
	}
	ctx = instanceServicePkg.WithGPUChoices(ctx, choices)
	if c.Query("preview") == "true" {
		previewPower(c, ctx, ID, "start", actor)
		return
	}
	err := instanceService.StartContainer(instanceServicePkg.WithBorrowConfirmation(ctx, c.Query("allowBorrow") == "true", actor, c.Query("borrowToken")), ID, utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority)
	if err != nil {
		recordAdmissionDenial(c, err)
		global.GVA_LOG.Error("启动容器失败!", zap.Error(err))
		response.FailWithMessage("启动容器失败:"+err.Error(), c)
		return
	}
	response.OkWithMessage("启动成功", c)
}

// StopContainer 停止容器
// @Tags Instance
// @Summary 停止容器
// @Security ApiKeyAuth
// @Accept application/json
// @Produce application/json
// @Param ID query string true "实例ID"
// @Success 200 {object} response.Response{msg=string} "停止成功"
// @Router /instance/stopContainer [post]
func (instanceApi *InstanceApi) StopContainer(c *gin.Context) {
	ctx := c.Request.Context()
	ID := c.Query("ID")
	if ID == "" {
		response.FailWithMessage("实例ID不能为空", c)
		return
	}
	if !requireInstanceOwner(c, ID) {
		return
	}
	err := instanceService.StopContainer(ctx, ID)
	if err != nil {
		global.GVA_LOG.Error("停止容器失败!", zap.Error(err))
		response.FailWithMessage("停止容器失败:"+err.Error(), c)
		return
	}
	response.OkWithMessage("停止成功", c)
}

// RestartContainer 重启容器
// @Tags Instance
// @Summary 重启容器
// @Security ApiKeyAuth
// @Accept application/json
// @Produce application/json
// @Param ID query string true "实例ID"
// @Success 200 {object} response.Response{msg=string} "重启成功"
// @Router /instance/restartContainer [post]
func (instanceApi *InstanceApi) RestartContainer(c *gin.Context) {
	ctx := c.Request.Context()
	ID := c.Query("ID")
	if ID == "" {
		response.FailWithMessage("实例ID不能为空", c)
		return
	}
	if !requireInstanceOwner(c, ID) {
		return
	}
	actor := utils.GetUserID(c)
	choices, ok := powerChoices(c)
	if !ok {
		return
	}
	ctx = instanceServicePkg.WithGPUChoices(ctx, choices)
	if c.Query("preview") == "true" {
		previewPower(c, ctx, ID, "restart", actor)
		return
	}
	err := instanceService.RestartContainer(instanceServicePkg.WithBorrowConfirmation(ctx, c.Query("allowBorrow") == "true", actor, c.Query("borrowToken")), ID, utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority)
	if err != nil {
		recordAdmissionDenial(c, err)
		global.GVA_LOG.Error("重启容器失败!", zap.Error(err))
		response.FailWithMessage("重启容器失败:"+err.Error(), c)
		return
	}
	response.OkWithMessage("重启成功", c)
}

// GetContainerLogs 获取容器日志
// @Tags Instance
// @Summary 获取容器日志
// @Security ApiKeyAuth
// @Accept application/json
// @Produce application/json
// @Param ID query string true "实例ID"
// @Param tail query string false "日志行数"
// @Success 200 {object} response.Response{data=string,msg=string} "获取成功"
// @Router /instance/getContainerLogs [get]
func (instanceApi *InstanceApi) GetContainerLogs(c *gin.Context) {
	ctx := c.Request.Context()
	c.Header("Cache-Control", "no-store")
	target := containerTarget(c)
	if target == nil {
		return
	}
	tail := c.DefaultQuery("tail", "100")
	lines, err := strconv.ParseUint(tail, 10, 16)
	if err != nil || lines == 0 || lines > 1000 {
		response.FailWithMessage("请选择 1 到 1000 行日志", c)
		return
	}
	logs, err := instanceService.GetContainerLogs(ctx, target, tail)
	if err != nil {
		response.FailWithMessage("无法读取实例日志，请减少行数或检查容器状态", c)
		return
	}
	response.OkWithData(logs, c)
}

// ContainerTerminal 容器终端WebSocket
// @Tags Instance
// @Summary 容器终端WebSocket
// @Security ApiKeyAuth
// @Param ID query string true "实例ID"
// @Param shell query string false "Shell类型 (bash/sh)" default="bash"
// @Router /instance/terminal [get]
func (instanceApi *InstanceApi) ContainerTerminal(c *gin.Context) {
	target := containerTarget(c)
	if target == nil {
		return
	}
	if err := instanceServicePkg.RequireSystemDiskWrite(c.Request.Context(), *target); err != nil {
		recordDiskDenial(c, err)
		response.FailWithMessage(err.Error(), c)
		return
	}
	shell := c.DefaultQuery("shell", "bash")
	if shell != "bash" && shell != "sh" {
		shell = "bash"
	}
	instanceService.HandleTerminal(c, target, shell)
}
