package system

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	instanceReq "github.com/flipped-aurora/gin-vue-admin/server/model/instance/request"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/datasetlibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/hostmetrics"
	"github.com/flipped-aurora/gin-vue-admin/server/service/hostsystem"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/jumpbox"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

func (s *SystemApi) RequireHostAdmin(c *gin.Context) {
	if utils.GetUserAuthorityId(c) != system.MedAIAdminAuthority {
		response.NoPermission(c)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Next()
}

func (s *SystemApi) MemberContainers(c *gin.Context) {
	var instances instance.InstanceService
	result, err := instances.MemberContainers(c.Request.Context())
	if err != nil {
		global.GVA_LOG.Error("读取成员容器失败", zap.Error(err))
		response.FailWithMessage("暂时无法读取成员容器", c)
		return
	}
	response.OkWithData(result, c)
}

func (s *SystemApi) OpenHostFiles(c *gin.Context, write bool) (*filemanager.Scope, bool) {
	configPath := ""
	if global.GVA_VP != nil {
		configPath = global.GVA_VP.ConfigFileUsed()
	}
	scope, err := filemanager.OpenHost(configPath, global.GVA_CONFIG.Jumpbox.HostKey)
	if err != nil {
		response.FailWithMessage("无法打开宿主机文件系统，请检查权限", c)
		return nil, false
	}
	if write {
		scope.CheckDirectoryMutation(func(directory string) error {
			if err := instance.CheckWorkspaceDirectory(directory); err != nil {
				return err
			}
			return instance.CheckDatasetDirectory(c.Request.Context(), directory)
		})
	}
	return scope, true
}

func (s *SystemApi) OpenDatasetFiles(c *gin.Context, write bool) (*filemanager.Scope, bool) {
	ownerID := utils.GetUserID(c)
	admin := utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority
	visibility := instanceModel.DatasetLegacy
	if values, found := c.GetQueryArray("visibility"); found {
		if len(values) != 1 || (values[0] != string(instanceModel.DatasetPublic) && values[0] != string(instanceModel.DatasetPrivate)) {
			response.FailWithMessage("请选择公共或私有数据集", c)
			return nil, false
		}
		visibility = instanceModel.DatasetVisibility(values[0])
	}
	writable := admin || visibility == instanceModel.DatasetPrivate
	if ownerID == 0 || (!admin && visibility == instanceModel.DatasetLegacy) || (write && !writable) {
		response.NoPermission(c)
		return nil, false
	}
	c.Header("Cache-Control", "private, no-store")
	if c.QueryArray("versionId") != nil || c.QueryArray("reviewId") != nil {
		version, err := utils.ParseComputeID(c.Query("versionId"))
		review, reviewErr := utils.ParseComputeID(c.DefaultQuery("reviewId", "0"))
		download, _ := strconv.ParseBool(c.Query("download"))
		if write || err != nil || version == 0 || reviewErr != nil || len(c.QueryArray("versionId")) != 1 ||
			len(c.QueryArray("reviewId")) > 1 || (review != 0 && download) {
			response.NoPermission(c)
			return nil, false
		}
		scope, actualOwner, err := (datasetlibrary.Viewer{ID: ownerID, Admin: admin}).Open(c.Request.Context(), visibility, version, review)
		c.Set("auditOwnerID", actualOwner)
		if err != nil {
			response.NoPermission(c)
			return nil, false
		}
		return scope, false
	}
	scope, err := filemanager.OpenDatasets(visibility, ownerID, true)
	if err != nil {
		response.FailWithMessage("无法打开数据集库，请检查目录配置和权限", c)
		return nil, false
	}
	if visibility == instanceModel.DatasetPublic {
		var roots []string
		if err := global.GVA_DB.WithContext(c.Request.Context()).Model(&instanceModel.DatasetVersion{}).
			Where("visibility = ? AND owner_id = 0 AND in_place_path <> ''", visibility).
			Pluck("in_place_path", &roots).Error; err != nil {
			scope.Close()
			response.FailWithMessage("无法核对公开数据集登记", c)
			return nil, false
		}
		scope.ExcludeRegisteredRoots(roots)
	}
	// Only unversioned private leftovers can still be removed. No legacy
	// operation can add content to a member's library without approval.
	if visibility == instanceModel.DatasetPrivate && write && c.Request.Method != "DELETE" {
		message := "请通过传输中心申请审批后入库"
		if err := instance.RequireDatasetWrite(c.Request.Context(), scope, visibility, ownerID, admin); err != nil {
			c.Set("auditReason", "storage_quota_unavailable")
			message += "。" + err.Error()
		}
		scope.Close()
		response.FailWithMessage(message, c)
		return nil, false
	}
	if write && visibility != instanceModel.DatasetLegacy && c.Request.Method != "DELETE" && !strings.HasSuffix(c.FullPath(), "/files/rename") {
		if err := instance.RequireDatasetWrite(c.Request.Context(), scope, visibility, ownerID, admin); err != nil {
			scope.Close()
			c.Set("auditReason", "storage_quota_unavailable")
			response.FailWithMessage(err.Error(), c)
			return nil, false
		}
	}
	if write {
		scope.CheckDirectoryMutation(func(directory string) error {
			return instance.CheckDatasetDirectory(c.Request.Context(), directory)
		})
	}
	return scope, admin && visibility != instanceModel.DatasetPrivate
}

func (s *SystemApi) DatasetTree(c *gin.Context) {
	scope, _ := s.OpenDatasetFiles(c, false)
	if scope == nil {
		return
	}
	defer scope.Close()
	if c.Query("browse") == "true" {
		offset, err := strconv.Atoi(c.DefaultQuery("offset", "0"))
		if err != nil || offset < 0 {
			response.FailWithMessage("数据集目录页码无效", c)
			return
		}
		page, err := scope.BrowseDatasetFolders(c.Request.Context(), c.Query("path"), c.Query("q"), offset)
		if err != nil {
			response.FailWithMessage("无法读取所选数据集目录，请检查路径和权限", c)
			return
		}
		response.OkWithData(page, c)
		return
	}
	tree, err := scope.DatasetTree(c.Request.Context())
	if err != nil {
		response.FailWithMessage("无法读取数据集目录，请检查目录配置和权限", c)
		return
	}
	response.OkWithData(tree, c)
}

func (s *SystemApi) Monitor(c *gin.Context) {
	result, err := hostmetrics.History(c.Query("range"))
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	response.OkWithData(result, c)
}

func (s *SystemApi) HostProcesses(c *gin.Context) {
	sortBy := c.DefaultQuery("sort", "cpu")
	if sortBy != "cpu" && sortBy != "memory" && sortBy != "pid" {
		response.FailWithMessage("排序方式必须为 cpu、memory 或 pid", c)
		return
	}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "100"))
	if err != nil || limit < 1 || limit > 500 {
		response.FailWithMessage("进程数量必须为 1 至 500", c)
		return
	}
	processes := hostmetrics.Processes(c.Query("q"), sortBy, limit)
	response.OkWithData(gin.H{"processes": processes}, c)
}

func (s *SystemApi) HostProcess(c *gin.Context) {
	pid, err := strconv.Atoi(c.Param("pid"))
	if err != nil || pid <= 0 {
		response.FailWithMessage("进程 PID 无效", c)
		return
	}
	process, err := hostmetrics.ProcessDetail(pid)
	if err != nil {
		response.FailWithMessage("进程已退出或系统权限不足", c)
		return
	}
	response.OkWithData(process, c)
}

func (s *SystemApi) KillHostProcess(c *gin.Context) {
	pid, err := strconv.Atoi(c.Param("pid"))
	if err != nil || pid <= 0 {
		response.FailWithMessage("进程 PID 无效", c)
		return
	}
	var input struct {
		StartTicks uint64 `json:"startTicks"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if err := c.ShouldBindJSON(&input); err != nil && err != io.EOF {
		response.FailWithMessage("进程终止参数无效", c)
		return
	}
	if err := hostmetrics.Terminate(pid, input.StartTicks); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	response.OkWithMessage("已发送终止信号", c)
}

func (s *SystemApi) HostSSH(c *gin.Context) {
	instances, _, err := (&instance.InstanceService{}).GetInstanceInfoList(c.Request.Context(), instanceReq.InstanceSearch{}, utils.GetUserID(c), true)
	if err != nil {
		response.FailWithMessage("无法读取实例 SSH 状态", c)
		return
	}
	type access struct {
		ID              uint    `json:"id"`
		Name            *string `json:"name"`
		UserName        string  `json:"userName"`
		ContainerStatus *string `json:"containerStatus"`
		SshAuthMode     string  `json:"sshAuthMode"`
		HasSshPassword  bool    `json:"hasSshPassword"`
		SSHCommand      string  `json:"sshCommand"`
		CanReset        bool    `json:"canReset"`
	}
	rows := make([]access, 0, len(instances))
	for _, row := range instances {
		_, command := jumpbox.DirectCommand(row.ID)
		rows = append(rows, access{row.ID, row.Name, row.UserName, row.ContainerStatus, row.SshAuthMode, row.HasSshPassword, command, row.UserId != nil && *row.UserId == int64(utils.GetUserID(c))})
	}
	response.OkWithData(gin.H{
		"sshd": hostsystem.SSHOverview(c.Request.Context()), "jumpbox": jumpbox.Status(), "instances": rows,
	}, c)
}

func (s *SystemApi) HostDisk(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	mounts, err := hostmetrics.MountedDisks()
	if err != nil {
		response.FailWithMessage("无法读取系统挂载点", c)
		return
	}
	devices, err := hostmetrics.BlockDevices()
	if err != nil {
		response.FailWithMessage("无法读取物理磁盘", c)
		return
	}
	docker, err := hostsystem.DockerDiskUsage(ctx)
	if err != nil {
		global.GVA_LOG.Warn("读取 Docker 磁盘用量失败", zap.Error(err))
		docker.Unavailable = "无法读取 Docker 用量，请检查 Docker 服务和系统权限"
	}
	workspaces, err := instance.LocalWorkspaceUsage(ctx)
	if err != nil {
		response.FailWithMessage("无法读取实例工作区统计", c)
		return
	}
	response.OkWithData(gin.H{"mounts": mounts, "blockDevices": devices, "docker": docker, "workspaces": workspaces}, c)
}

func (s *SystemApi) PruneHostDisk(c *gin.Context) {
	var input struct {
		Confirm bool `json:"confirm"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if err := c.ShouldBindJSON(&input); err != nil || !input.Confirm {
		response.FailWithMessage("请先确认清理 Docker 悬空镜像和构建缓存", c)
		return
	}
	result, err := hostsystem.DockerPrune(c.Request.Context())
	if err != nil {
		response.FailWithDetailed(result, err.Error(), c)
		return
	}
	response.OkWithDetailed(result, "Docker 清理完成", c)
}
