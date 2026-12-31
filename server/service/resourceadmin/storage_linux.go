package resourceadmin

import (
	"context"
	"fmt"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/audit"
	"github.com/flipped-aurora/gin-vue-admin/server/service/datasetlibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"time"
)

var storageWake = make(chan struct{}, 1)

func otherDisk(storage string) string {
	if storage == "ssd" {
		return "hdd"
	}
	return "ssd"
}

func QueueStorage(ctx context.Context, actor, dataset, id uint, disk string) error {
	db := global.GVA_DB.WithContext(ctx)
	if actor == 0 || dataset == 0 || id == 0 || !allowed(db, actor, true) {
		return ErrDenied
	}
	if !filemanager.SSDReady() {
		return Message("SSD 暂不可用，未移动任何文件")
	}
	var v model.DatasetVersion
	if db.Omit("Manifest").Where("dataset_id=?", dataset).First(&v, id).Error != nil || disk != otherDisk(v.Storage) || v.StorageMove != "" {
		return errChanged
	}
	if free := transfer.DatasetSpace(ctx, string(v.Visibility), v.OwnerID, disk); free < max(v.Size, int64(v.InPlaceDiskBytes)) {
		return Message("目标盘剩余空间或账号额度不足")
	}
	err := filemanager.WithDatasetMutation(func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			var n int64
			if tx.Model(&Move{}).Where("kind=? AND resource_id=? AND status IN ?", "dataset", dataset, activeStates).Count(&n).Error != nil || n != 0 {
				return errBusy
			}
			if datasetlibrary.StorageIdle(tx, v) != nil {
				return Message("请先解除关联实例的挂载，并等待传输和审批结束")
			}
			res := tx.Model(&model.DatasetVersion{}).Where("id=? AND dataset_id=? AND storage=? AND storage_move='' AND digest=? AND visibility=? AND owner_id=?", id, dataset, v.Storage, v.Digest, v.Visibility, v.OwnerID).Updates(map[string]any{"storage_move": queued, "storage_token": uuid.NewString(), "storage_error": "", "storage_source": 0, "storage_dest": 0})
			if res.Error != nil || res.RowsAffected != 1 {
				return errChanged
			}
			return nil
		})
	})
	if err == nil {
		select {
		case storageWake <- struct{}{}:
		default:
		}
	}
	return err
}

func storageRow(db *gorm.DB, v model.DatasetVersion) *gorm.DB {
	return db.Model(&model.DatasetVersion{}).Where("id=? AND storage_token=? AND storage_move=? AND storage=?", v.ID, v.StorageToken, v.StorageMove, v.Storage)
}

func copyStorage(ctx context.Context, db *gorm.DB, v *model.DatasetVersion) error {
	dest := otherDisk(v.Storage)
	src, err := filemanager.OpenDatasetStorage(v.Visibility, v.OwnerID, false, v.Storage)
	if err != nil {
		return errStore
	}
	defer src.Close()
	var dst *filemanager.Scope
	if dest == "ssd" {
		dst, err = instance.SSDTarget(ctx, string(v.Visibility), v.OwnerID)
	} else {
		dst, err = instance.TransferTarget(ctx, string(v.Visibility), v.OwnerID, 0)
	}
	if err != nil {
		return Message("目标盘或账号配额不可用")
	}
	defer dst.Close()
	ctx, finish := filemanager.TrackPublication(ctx, "storage", v.ID)
	defer finish()
	filemanager.SetPublicationStage(ctx, "copying")
	err = transfer.WithDatasetSpace(ctx, string(v.Visibility), v.OwnerID, dest, max(v.Size, int64(v.InPlaceDiskBytes)), func(ctx context.Context) error {
		var e error
		v.StorageSource, v.StorageDest, e = dst.StageStorage(ctx, src, *v)
		if e != nil {
			return Message("复制或校验未通过，请检查文件清单和空间")
		}
		return nil
	})
	if err != nil {
		if _, ok := err.(Message); ok {
			return err
		}
		return Message("目标盘空间或账号额度不足")
	}
	// Persist both inode identities before rename. Recovery only reclaims
	// the unpublished destination until the catalog transaction commits.
	if storageRow(db, *v).Updates(map[string]any{"storage_source": v.StorageSource, "storage_dest": v.StorageDest}).RowsAffected != 1 {
		return errStore
	}
	return filemanager.WithDatasetMutation(func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			if datasetlibrary.StorageIdle(tx, *v) != nil {
				return errBusy
			}
			if err := dst.InstallStorage(src, *v); err != nil {
				return errStore
			}
			res := storageRow(tx, *v).Where("digest=? AND owner_id=? AND visibility=?", v.Digest, v.OwnerID, v.Visibility).Updates(map[string]any{"storage": dest, "storage_move": cleanup})
			if res.Error != nil || res.RowsAffected != 1 {
				return errChanged
			}
			return audit.RecordSystemTx(tx, system.ComputeEvent{Action: "dataset.storage." + dest, Policy: "library.v1", Target: fmt.Sprintf("version/%d", v.ID), OwnerID: v.OwnerID, Result: "success"})
		})
	})
}

func processStorage(ctx context.Context, db *gorm.DB, v model.DatasetVersion) {
	if v.StorageMove == queued {
		if storageRow(db, v).Update("storage_move", copying).RowsAffected != 1 {
			return
		}
		v.StorageMove = copying
		if err := copyStorage(ctx, db, &v); err != nil {
			if storageRow(db, v).Updates(map[string]any{"storage_move": discard, "storage_error": Reason(err)}).RowsAffected != 1 {
				return
			}
			v.StorageMove = discard
		} else {
			v.StorageMove = cleanup
			v.Storage = otherDisk(v.Storage)
		}
	} else if v.StorageMove == copying {
		if storageRow(db, v).Updates(map[string]any{"storage_move": discard, "storage_error": "移动中断，原版本仍在原盘，请重试"}).RowsAffected != 1 {
			return
		}
		v.StorageMove = discard
	}
	if v.StorageMove != cleanup && v.StorageMove != discard {
		return
	}
	disk := otherDisk(v.Storage)
	if v.StorageMove == cleanup {
		if !filemanager.StorageInstalled(v) {
			return
		}
	}
	root, err := filemanager.OpenDatasetStorage(v.Visibility, v.OwnerID, false, disk)
	if err != nil {
		if v.StorageMove != discard || v.StorageDest != 0 || !filemanager.SSDReady() {
			return
		}
	} else {
		defer root.Close()
		if err = root.ReclaimStorage(v, v.StorageMove == cleanup); err != nil {
			return
		}
	}
	storageRow(db, v).Updates(map[string]any{"storage_move": "", "storage_token": "", "storage_source": 0, "storage_dest": 0})
}

func runStorage(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for ctx.Err() == nil {
		db := global.GVA_DB.WithContext(ctx)
		var rows []model.DatasetVersion
		if db.Select("id").Where("storage_move <> ''").Order("id").Find(&rows).Error == nil {
			for _, row := range rows {
				var v model.DatasetVersion
				if db.First(&v, row.ID).Error == nil && v.StorageToken != "" {
					processStorage(ctx, db, v)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-storageWake:
		case <-tick.C:
		}
	}
}
