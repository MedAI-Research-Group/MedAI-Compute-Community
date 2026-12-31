package system

import (
	files "github.com/flipped-aurora/gin-vue-admin/server/api/v1/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/middleware"
	"github.com/gin-gonic/gin"
)

func (s *SysRouter) InitHostSystemRouter(router *gin.RouterGroup) {
	host := router.Group("hostSystem", systemApi.RequireHostAdmin)
	host.GET("audit", systemApi.ComputeAudit)
	host.POST("gpuMaintenance", middleware.OperationRecord(), systemApi.GPUMaintenance)
	for _, method := range []string{"GET", "POST", "DELETE"} {
		host.Handle(method, "networkPolicy", systemApi.NetworkPolicy)
		host.Handle(method, "devComponents", systemApi.DevComponents)
	}
	host.GET("memberContainers", systemApi.MemberContainers)
	files.Register(host.Group("files"), host.Group("files", middleware.OperationRecord()), systemApi.OpenHostFiles)
	host.GET("monitor", systemApi.Monitor)
	host.GET("processes", systemApi.HostProcesses)
	host.GET("processes/:pid", systemApi.HostProcess)
	host.POST("processes/:pid/kill", middleware.OperationRecord(), systemApi.KillHostProcess)
	host.GET("ssh/overview", systemApi.HostSSH)
	host.GET("ssh/account", systemApi.HostAccount)
	host.GET("disk/overview", systemApi.HostDisk)
	host.POST("disk/prune", middleware.OperationRecord(), systemApi.PruneHostDisk)
}

func (s *SysRouter) InitDatasetsRouter(router *gin.RouterGroup) {
	datasets := router.Group("datasets")
	files.Register(datasets.Group("files"), datasets.Group("files", middleware.OperationRecord()), systemApi.OpenDatasetFiles)
	datasets.GET("tree", systemApi.DatasetTree)
}
