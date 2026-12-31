package instance

import (
	files "github.com/flipped-aurora/gin-vue-admin/server/api/v1/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/middleware"
	"github.com/gin-gonic/gin"
)

type InstanceRouter struct{}

// Like the dataset file routes, the library is available to every authenticated
// account. The service enforces ownership, visibility and reviewer access.
func (s *InstanceRouter) InitDatasetLibrary(router *gin.RouterGroup) {
	group := router.Group("instance")
	group.GET("datasetLibrary", instanceApi.DatasetLibrary)
	group.PUT("datasetLibrary", instanceApi.UpdateDataset)
	group.GET("resourceOwners", instanceApi.ResourceOwners)
	group.GET("resourceMoves", instanceApi.ResourceMoves)
	group.GET("datasetDuplicates", instanceApi.DatasetDuplicates)
	group.POST("datasetDuplicates", instanceApi.DatasetDuplicates)
	group.GET("resourceApprovals", instanceApi.ResourceApprovals)
	group.DELETE("datasetLibrary", instanceApi.DeleteDataset)
	group.GET("datasetImpact", instanceApi.DatasetImpact)
	group.POST("datasetReview", instanceApi.DatasetReview)
	group.PUT("datasetReview", instanceApi.DatasetReview)
}

// InitInstanceRouter 初始化 实例管理 路由信息
func (s *InstanceRouter) InitInstanceRouter(Router *gin.RouterGroup, PublicRouter *gin.RouterGroup) {
	instanceRouter := Router.Group("instance")
	instanceRouter.Use(middleware.OperationRecord())
	instanceRouterWithoutRecord := Router.Group("instance")
	for _, method := range []string{"GET", "POST", "PUT"} {
		instanceRouterWithoutRecord.Handle(method, "transfers", instanceApi.Transfers)
	}
	instanceRouterWithoutAuth := PublicRouter.Group("instance")
	files.Register(instanceRouterWithoutRecord.Group("files"), instanceRouter.Group("files"), instanceApi.OpenWorkspace)
	workDirectories := Router.Group("workDirectories")
	workDirectoryChanges := workDirectories.Group("", middleware.OperationRecord())
	files.Register(workDirectories.Group("files"), workDirectoryChanges.Group("files"), instanceApi.OpenWorkDirectoryFiles)
	workDirectories.GET("list", instanceApi.ListWorkDirectories)
	workDirectories.GET("copies", instanceApi.ListWorkDirectoryCopies)
	workDirectoryChanges.PUT("owner", instanceApi.AssignWorkDirectory)
	workDirectoryChanges.POST("copy", instanceApi.CopyWorkDirectory)
	workDirectoryChanges.DELETE("delete", instanceApi.DeleteWorkDirectory)
	{
		instanceRouter.POST("createInstance", instanceApi.CreateInstance) // 新建实例管理
		for _, method := range []string{"GET", "POST", "PUT"} {
			instanceRouterWithoutRecord.Handle(method, "idle", instanceApi.Idle)
		}
		instanceRouterWithoutRecord.GET("gpuInventory", instanceApi.GPUInventory)
		instanceRouterWithoutRecord.GET("specCapacity", instanceApi.SpecCapacity)
		instanceRouterWithoutRecord.GET("gpuOptions", instanceApi.GPUOptions)
		instanceRouterWithoutRecord.POST("gpuInventory", instanceApi.GPUInventory)
		instanceRouterWithoutRecord.POST("switchSpec", instanceApi.SwitchSpec)
		instanceRouterWithoutRecord.GET("switchProgress", instanceApi.SwitchProgress)
		instanceRouterWithoutRecord.POST("gpuRecall", instanceApi.GPURecall)
		for _, method := range []string{"GET", "POST"} {
			instanceRouterWithoutRecord.Handle(method, "gpuQueue", instanceApi.GPUQueue)
			instanceRouterWithoutRecord.Handle(method, "gpuSharing", instanceApi.GPUSharing)
			instanceRouterWithoutRecord.Handle(method, "gpuGrant", instanceApi.GPUGrant)
			instanceRouterWithoutRecord.Handle(method, "shutdownPlan", instanceApi.ShutdownPlan)
			instanceRouterWithoutRecord.Handle(method, "training", instanceApi.Training)
			instanceRouterWithoutRecord.Handle(method, "notices", instanceApi.Notices)
			instanceRouterWithoutRecord.Handle(method, "gpuUsage", instanceApi.GPUUsage)
		}
		instanceRouterWithoutRecord.POST("idleStop", instanceApi.IdleStop)
		instanceRouterWithoutRecord.POST("jupyter", instanceApi.Jupyter)
		instanceRouterWithoutRecord.POST("tensorboard", instanceApi.TensorBoard)
		instanceRouterWithoutRecord.GET("computeQuota", instanceApi.ComputeQuota)
		instanceRouterWithoutRecord.PUT("computeQuota", instanceApi.ComputeQuota)
		instanceRouterWithoutRecord.GET("systemDisk", instanceApi.SystemDisk)
		instanceRouterWithoutRecord.PUT("systemDisk", instanceApi.SystemDisk)
		instanceRouterWithoutRecord.GET("storageQuota", instanceApi.StorageQuota)
		instanceRouterWithoutRecord.PUT("storageQuota", instanceApi.StorageQuota)
		instanceRouterWithoutRecord.POST("dependencies", instanceApi.Environment)
		instanceRouterWithoutRecord.GET("environmentInventory", instanceApi.EnvironmentInventory)
		for _, method := range []string{"GET", "POST", "DELETE"} {
			instanceRouterWithoutRecord.Handle(method, "snapshots", instanceApi.Environment)
		}
		instanceRouterWithoutRecord.GET("sshKeys", instanceApi.SSHKeys)
		instanceRouterWithoutRecord.GET("remoteSSH", instanceApi.RemoteSSH)
		instanceRouter.POST("sshKeys", instanceApi.SSHKeys)
		instanceRouter.DELETE("sshKeys", instanceApi.SSHKeys)
		instanceRouter.POST("resetPassword", instanceApi.ResetPassword)
		instanceRouter.POST("revealPassword", instanceApi.RevealPassword)
		instanceRouter.DELETE("deleteInstance", instanceApi.DeleteInstance)           // 删除实例管理
		instanceRouter.DELETE("deleteInstanceByIds", instanceApi.DeleteInstanceByIds) // 批量删除实例管理
		instanceRouter.PUT("updateInstance", instanceApi.UpdateInstance)              // 更新实例管理
	}
	{
		instanceRouterWithoutRecord.GET("findInstance", instanceApi.FindInstance)           // 根据ID获取实例管理
		instanceRouterWithoutRecord.GET("getInstanceList", instanceApi.GetInstanceList)     // 获取实例管理列表
		instanceRouterWithoutRecord.GET("getAvailableNodes", instanceApi.GetAvailableNodes) // 根据产品规格获取可用节点
		instanceRouterWithoutRecord.POST("startInstance", instanceApi.StartContainer)
		instanceRouterWithoutRecord.POST("stopInstance", instanceApi.StopContainer)
		instanceRouterWithoutRecord.POST("restartInstance", instanceApi.RestartContainer)
		instanceRouterWithoutRecord.POST("startContainer", instanceApi.StartContainer)     // 启动容器
		instanceRouterWithoutRecord.POST("stopContainer", instanceApi.StopContainer)       // 停止容器
		instanceRouterWithoutRecord.POST("restartContainer", instanceApi.RestartContainer) // 重启容器
		instanceRouterWithoutRecord.GET("getContainerLogs", instanceApi.GetContainerLogs)  // 获取容器日志
		instanceRouterWithoutRecord.GET("terminal", instanceApi.ContainerTerminal)         // 容器终端WebSocket
	}
	{
		instanceRouterWithoutRecord.GET("getInstanceDataSource", instanceApi.GetInstanceDataSource) // 获取实例管理数据源
		instanceRouterWithoutAuth.GET("getInstancePublic", instanceApi.GetInstancePublic)           // 实例管理开放接口
	}
}
