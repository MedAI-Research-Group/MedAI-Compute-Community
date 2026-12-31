package initialize

import (
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/product"
	port "github.com/flipped-aurora/gin-vue-admin/server/plugin/portforward/model"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/resourceadmin"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"gorm.io/gorm"
)

func bizModel() error {
	db := global.GVA_DB
	if err := db.AutoMigrate(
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
		resourceadmin.Move{},
		resourceadmin.DuplicateScan{},
		instance.StorageSnapshot{},
		instance.ComputeQuota{},
		instance.IdlePolicy{},
		instance.GPURequest{},
		instance.GPUControl{},
		instance.GPUControlEvent{},
		instance.GPUOwnership{},
		instance.GPURecall{},
		instance.HostGPUHold{},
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
	); err != nil {
		return err
	}
	// Keep old receipts, but let a removed public copy be reviewed again.
	versions := &modellibrary.Version{}
	if db.Migrator().HasIndex(versions, "library_model_version") {
		if err := db.Unscoped().Model(versions).Where("deleted_at IS NOT NULL AND retired_id = 0").Update("retired_id", gorm.Expr("id")).Error; err != nil {
			return err
		}
		if err := db.Migrator().DropIndex(versions, "library_model_version"); err != nil {
			return err
		}
	}
	deleted := db.Unscoped().Model(versions).Select("id").Where("deleted_at IS NOT NULL")
	if err := db.Model(&modellibrary.Review{}).Where("status = ? AND published_id IN (?)", "published", deleted).Update("status", "removed").Error; err != nil {
		return err
	}
	return migrateDatasetNumbers(db)
}

// AutoMigrate creates the live-version index but leaves the older two-column
// constraint in place. Preserve all receipt IDs when retiring that constraint.
func migrateDatasetNumbers(db *gorm.DB) error {
	const oldIndex = "dataset_number"
	versions := &instance.DatasetVersion{}
	if !db.Migrator().HasIndex(versions, oldIndex) {
		return nil
	}
	if err := db.Unscoped().Model(versions).Where("deleted_at IS NOT NULL AND retired_id = 0").
		Update("retired_id", gorm.Expr("id")).Error; err != nil {
		return err
	}
	return db.Migrator().DropIndex(versions, oldIndex)
}
