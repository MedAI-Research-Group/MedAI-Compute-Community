package initialize

import (
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/product"
	port "github.com/flipped-aurora/gin-vue-admin/server/plugin/portforward/model"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
)

func bizModel() error {
	return global.GVA_DB.AutoMigrate(
		imageregistry.ImageRegistry{},
		computenode.ComputeNode{},
		product.ProductSpec{},
		instance.Instance{},
		instance.RuntimeIdentity{},
		instance.SSHKey{},
		instance.WorkDirectory{},
		instance.WorkDirectoryCopy{},
		transfer.Record{},
		transfer.Grant{},
		instance.SystemDiskLimit{},
		instance.StorageLimit{},
		instance.Dataset{},
		instance.DatasetVersion{},
		instance.DatasetReview{},
		instance.StorageSnapshot{},
		instance.ComputeQuota{},
		instance.IdlePolicy{},
		instance.GPURequest{},
		instance.GPUControl{},
		instance.GPUControlEvent{},
		instance.GPUOwnership{},
		instance.GPURecall{},
		instance.GPUSharingEvent{},
		instance.GPUQueuePolicy{},
		instance.QueueCommand{},
		instance.GPUGrant{},
		instance.GPUGrantReviewer{},
		instance.SwitchHandoff{},
		instance.GPUGrantEvent{},
		instance.ShutdownPlan{},
		instance.TrainingRun{},
		modellibrary.Model{},
		modellibrary.Version{},
		modellibrary.Review{},
		instance.ResearchBinding{},
		instance.Notice{},
		instance.NoticeBinding{},
		instance.NoticeChannel{},
		instance.GPUAllocation{},
		instance.GPUReading{},
		instance.GPUReportGrant{},
		instance.ExperimentGrant{},
		instance.Activity{},
		port.PortForward{},
	)
}
