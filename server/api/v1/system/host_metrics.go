package system

import (
	"net/http"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpuguard"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpustatus"
	"github.com/flipped-aurora/gin-vue-admin/server/service/hostmetrics"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type maintenanceReport struct {
	*gpuguard.Status
	Containers []instance.MaintenanceContainer `json:"containers,omitempty"`
	Visitors   []gpuguard.Visitor              `json:"visitors,omitempty"`
}

func (s *SystemApi) HostMetrics(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	overview, err := (&instance.InstanceService{}).HostOverview(c.Request.Context(), utils.GetUserID(c), utils.GetUserAuthorityId(c))
	if err != nil {
		global.GVA_LOG.Error("读取实例概览失败", zap.Error(err))
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": response.ERROR, "msg": "实例概览暂不可用"})
		return
	}
	jumpbox := global.GVA_CONFIG.Jumpbox
	var top *hostmetrics.ProcessRanking
	admin := utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority
	var maintenance *maintenanceReport
	if guard := gpuguard.Read(admin); guard != nil {
		maintenance = &maintenanceReport{Status: guard}
		if admin {
			maintenance.Visitors = gpuguard.Visitors(utils.GetUserID(c))
		}
		if guard.State != "healthy" && gpuguard.Reminder(utils.GetUserID(c)) != "" {
			maintenance.Reason += " · " + gpuguard.ReminderText
		}
		if admin && len(guard.Active) > 0 {
			maintenance.Containers = instance.MaintenanceContainers(c.Request.Context(), guard.Active)
		}
	}
	if admin {
		top = hostmetrics.TopProcesses()
	}
	sample := hostmetrics.Latest()
	var gpuStatus map[int]gpustatus.Status
	if age := time.Since(sample.SampledAt); len(sample.GPUs) > 0 && age >= 0 && age <= hostmetrics.MaxGPUSampleAge {
		states, err := instance.DashboardGPUs().DashboardView(global.GVA_DB.WithContext(c.Request.Context()), utils.GetUserInfo(c), time.Now().UTC(), utils.PulseGPUWorkspace)
		if err != nil {
			global.GVA_LOG.Warn("读取 GPU 占用状态失败", zap.Error(err))
		}
		if states != nil {
			gpuStatus = gpustatus.ByIndex(sample.GPUs, states)
		}
	}
	response.OkWithData(struct {
		hostmetrics.Snapshot
		GPUGuard     *maintenanceReport          `json:"gpuGuard,omitempty"`
		GPUStatus    map[int]gpustatus.Status    `json:"gpuStatus,omitempty"`
		Jumpbox      gin.H                       `json:"jumpbox"`
		Instances    instance.InstanceOverview   `json:"instances"`
		TopProcesses *hostmetrics.ProcessRanking `json:"topProcesses,omitempty"`
	}{
		Snapshot: sample, GPUStatus: gpuStatus, Instances: overview, TopProcesses: top,
		GPUGuard: maintenance,
		Jumpbox:  gin.H{"host": jumpbox.ServerIp, "port": jumpbox.Port},
	}, c)
}

func (s *SystemApi) GPUMaintenance(c *gin.Context) {
	var in struct {
		Action       string `json:"action"`
		Confirmation string `json:"confirmation"`
		UserID       uint   `json:"userId"`
	}
	if c.ShouldBindJSON(&in) != nil {
		response.FailWithMessage("请核对维护参数", c)
		return
	}
	if utils.GetUserAuthorityId(c) != system.MedAIAdminAuthority {
		response.NoPermission(c)
		return
	}
	if in.Action == "remind" {
		if err := gpuguard.Remind(global.GVA_DB.WithContext(c.Request.Context()), utils.GetUserID(c), in.UserID); err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
		response.OkWithMessage("已发送站内维护提醒", c)
		return
	}
	if in.Action == "restartNow" {
		if err := gpuguard.RestartNow(c.Request.Context(), utils.GetUserID(c), in.Confirmation); err != nil {
			response.FailWithDetailed(gin.H{"visitors": gpuguard.Visitors(utils.GetUserID(c))}, err.Error(), c)
			return
		}
		response.OkWithMessage("已提交系统重启，连接将暂时中断", c)
		return
	}
	if err := gpuguard.Request(in.Action); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	response.OkWithMessage("已提交，等待宿主机确认", c)
}
