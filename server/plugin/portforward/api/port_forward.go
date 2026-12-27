package api

import (
	"fmt"
	"net"
	"os"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/plugin/portforward/model"
	"github.com/flipped-aurora/gin-vue-admin/server/plugin/portforward/model/request"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

var PortForward = new(portForward)

type portForward struct{}

func forwardingOwner(c *gin.Context) uint {
	if utils.GetUserAuthorityId(c) == 888 {
		return 0
	}
	return utils.GetUserID(c)
}

func requireForwardingOwner(c *gin.Context, id string) bool {
	owner := forwardingOwner(c)
	if owner == 0 {
		return true
	}
	rule, err := servicePortForward.GetPortForward(id)
	if err == nil && rule.OwnerID == owner {
		return true
	}
	response.NoPermission(c)
	return false
}

func validateRule(c *gin.Context, rule *model.PortForward) bool {
	rule.SourceIP = os.Getenv("EVAL_FORWARD_BIND")
	if rule.Protocol == "" {
		rule.Protocol = "tcp"
	}
	if net.ParseIP(rule.SourceIP) == nil || rule.SourcePort < 19000 || rule.SourcePort > 19049 ||
		rule.TargetPort < 1 || rule.TargetPort > 65535 || rule.Protocol != "tcp" || len(rule.Description) > 255 {
		response.FailWithMessage("端口转发仅使用 TCP 19000–19049，目标须为有效容器端口", c)
		return false
	}
	return authorizeForwardTarget(c, rule)
}

func authorizeForwardTarget(c *gin.Context, rule *model.PortForward) bool {
	var target instance.Instance
	db := global.GVA_DB.WithContext(c.Request.Context())
	if err := db.Select("id", "user_id", "dataset_mounts", "model_mounts").Where("id = ?", rule.InstanceID).First(&target).Error; err != nil {
		response.FailWithMessage("实例不可用", c)
		return false
	}
	userID := utils.GetUserID(c)
	admin := utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority
	if !target.CanReadContainer(userID, admin) || (rule.OwnerID != 0 && !target.CanReadContainer(rule.OwnerID, false)) {
		response.NoPermission(c)
		return false
	}
	if target.HasPrivateDatasets() || target.HasPrivateModels() {
		rule.OwnerID = userID
	}
	return true
}

// CreatePortForward 创建端口转发规则
// @Tags PortForward
// @Summary 创建端口转发规则
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body model.PortForward true "源IP、源端口、协议、目标IP、目标端口"
// @Success 200 {object} response.Response{msg=string} "创建成功"
// @Router /portForward/createPortForward [post]
func (a *portForward) CreatePortForward(c *gin.Context) {
	payload := struct {
		model.PortForward
		Enabled *bool `json:"status"`
	}{}
	err := c.ShouldBindJSON(&payload)
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	portForward := model.PortForward{
		OwnerID: forwardingOwner(c), InstanceID: payload.InstanceID, SourcePort: payload.SourcePort,
		Protocol: payload.Protocol, TargetPort: payload.TargetPort, Description: payload.Description,
		Status: payload.Enabled == nil || *payload.Enabled,
	}
	if !validateRule(c, &portForward) {
		return
	}
	err = servicePortForward.CreatePortForward(&portForward)
	if err != nil {
		global.GVA_LOG.Error("创建失败!", zap.Error(err))
		response.FailWithMessage(err.Error(), c)
		return
	}
	response.OkWithData(portForward, c)
}

// DeletePortForward 删除端口转发规则
// @Tags PortForward
// @Summary 删除端口转发规则
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data query model.PortForward true "删除端口转发规则"
// @Success 200 {object} response.Response{msg=string} "删除成功"
// @Router /portForward/deletePortForward [delete]
func (a *portForward) DeletePortForward(c *gin.Context) {
	ID := c.Query("ID")
	if !requireForwardingOwner(c, ID) {
		return
	}
	err := servicePortForward.DeletePortForward(ID)
	if err != nil {
		global.GVA_LOG.Error("删除失败!", zap.Error(err))
		response.FailWithMessage("删除失败", c)
		return
	}
	response.OkWithMessage("删除成功", c)
}

// DeletePortForwardByIds 批量删除端口转发规则
// @Tags PortForward
// @Summary 批量删除端口转发规则
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Success 200 {object} response.Response{msg=string} "批量删除成功"
// @Router /portForward/deletePortForwardByIds [delete]
func (a *portForward) DeletePortForwardByIds(c *gin.Context) {
	IDs := c.QueryArray("IDs[]")
	for _, id := range IDs {
		if !requireForwardingOwner(c, id) {
			return
		}
	}
	if err := servicePortForward.DeletePortForwardByIds(IDs); err != nil {
		global.GVA_LOG.Error("批量删除失败!", zap.Error(err))
		response.FailWithMessage("批量删除失败", c)
		return
	}
	response.OkWithMessage("批量删除成功", c)
}

// UpdatePortForward 更新端口转发规则
// @Tags PortForward
// @Summary 更新端口转发规则
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body model.PortForward true "更新端口转发规则"
// @Success 200 {object} response.Response{msg=string} "更新成功"
// @Router /portForward/updatePortForward [put]
func (a *portForward) UpdatePortForward(c *gin.Context) {
	var portForward model.PortForward
	err := c.ShouldBindJSON(&portForward)
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	id := fmt.Sprint(portForward.ID)
	if !requireForwardingOwner(c, id) {
		return
	}
	old, err := servicePortForward.GetPortForward(id)
	if err != nil {
		response.FailWithMessage("规则不存在", c)
		return
	}
	portForward.OwnerID = old.OwnerID
	if !validateRule(c, &portForward) {
		return
	}
	err = servicePortForward.UpdatePortForward(portForward)
	if err != nil {
		global.GVA_LOG.Error("更新失败!", zap.Error(err))
		response.FailWithMessage(err.Error(), c)
		return
	}
	response.OkWithMessage("更新成功", c)
}

// FindPortForward 用id查询端口转发规则
// @Tags PortForward
// @Summary 用id查询端口转发规则
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data query model.PortForward true "用id查询端口转发规则"
// @Success 200 {object} response.Response{data=model.PortForward,msg=string} "查询成功"
// @Router /portForward/findPortForward [get]
func (a *portForward) FindPortForward(c *gin.Context) {
	ID := c.Query("ID")
	if !requireForwardingOwner(c, ID) {
		return
	}
	rePortForward, err := servicePortForward.GetPortForward(ID)
	if err != nil {
		global.GVA_LOG.Error("查询失败!", zap.Error(err))
		response.FailWithMessage("查询失败", c)
		return
	}
	response.OkWithData(rePortForward, c)
}

// GetPortForwardList 分页获取端口转发规则列表
// @Tags PortForward
// @Summary 分页获取端口转发规则列表
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data query request.PortForwardSearch true "分页获取端口转发规则列表"
// @Success 200 {object} response.Response{data=response.PageResult,msg=string} "获取成功"
// @Router /portForward/getPortForwardList [get]
func (a *portForward) GetPortForwardList(c *gin.Context) {
	var pageInfo request.PortForwardSearch
	err := c.ShouldBindQuery(&pageInfo)
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	list, total, err := servicePortForward.GetPortForwardList(pageInfo, forwardingOwner(c))
	if err != nil {
		global.GVA_LOG.Error("获取失败!", zap.Error(err))
		response.FailWithMessage("获取失败", c)
		return
	}
	response.OkWithDetailed(response.PageResult{
		List:     list,
		Total:    total,
		Page:     pageInfo.Page,
		PageSize: pageInfo.PageSize,
	}, "获取成功", c)
}

// UpdatePortForwardStatus 更新端口转发规则状态
// @Tags PortForward
// @Summary 更新端口转发规则状态
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data query model.PortForward true "更新端口转发规则状态"
// @Success 200 {object} response.Response{msg=string} "更新成功"
// @Router /portForward/updatePortForwardStatus [put]
func (a *portForward) UpdatePortForwardStatus(c *gin.Context) {
	ID := c.Query("ID")
	status := c.Query("status") == "true"
	if !requireForwardingOwner(c, ID) {
		return
	}
	if status {
		rule, err := servicePortForward.GetPortForward(ID)
		if err != nil {
			response.FailWithMessage("规则不存在", c)
			return
		}
		if !authorizeForwardTarget(c, &rule) {
			return
		}
	}
	err := servicePortForward.UpdatePortForwardStatus(ID, status)
	if err != nil {
		global.GVA_LOG.Error("更新状态失败!", zap.Error(err))
		response.FailWithMessage("更新状态失败", c)
		return
	}
	response.OkWithMessage("更新状态成功", c)
}

// GetServerIP 获取服务器IP地址
// @Tags PortForward
// @Summary 获取服务器IP地址
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Success 200 {object} response.Response{data=object,msg=string} "获取成功"
// @Router /portForward/getServerIP [get]
func (a *portForward) GetServerIP(c *gin.Context) {
	response.OkWithData(gin.H{"ips": []string{os.Getenv("EVAL_FORWARD_BIND")}}, c)
}

// GetForwarderStatus 获取端口转发状态
// @Tags PortForward
// @Summary 获取端口转发运行状态
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param id query string true "规则ID"
// @Success 200 {object} response.Response{data=map[string]interface{},msg=string} "获取成功"
// @Router /portForward/getForwarderStatus [get]
func (a *portForward) GetForwarderStatus(c *gin.Context) {
	ID := c.Query("ID")
	if ID == "" {
		response.FailWithMessage("规则ID不能为空", c)
		return
	}

	// 验证ID格式
	_, err := parseUint(ID)
	if err != nil {
		response.FailWithMessage("无效的规则ID", c)
		return
	}

	// 获取转发器状态
	if !requireForwardingOwner(c, ID) {
		return
	}
	status := servicePortForward.GetForwarderStatus(ID)
	response.OkWithData(status, c)
}

// GetAllForwarderStatus 获取所有端口转发状态
// @Tags PortForward
// @Summary 获取所有端口转发运行状态
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Success 200 {object} response.Response{data=map[string]interface{},msg=string} "获取成功"
// @Router /portForward/getAllForwarderStatus [get]
func (a *portForward) GetAllForwarderStatus(c *gin.Context) {
	// 获取所有转发器状态
	status := servicePortForward.GetAllForwarderStatus(forwardingOwner(c))
	response.OkWithData(status, c)
}

// parseUint 解析uint ID
func parseUint(s string) (uint, error) {
	var id uint64
	_, err := fmt.Sscanf(s, "%d", &id)
	return uint(id), err
}
