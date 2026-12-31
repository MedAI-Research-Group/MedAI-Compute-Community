package datasetlibrary

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"gorm.io/gorm"
)

type Impact struct {
	Versions     int    `json:"versions"`
	Size         int64  `json:"size"`
	Mounts       int    `json:"mounts"`
	Transfers    int    `json:"transfers"`
	Reviews      int64  `json:"reviews"`
	Confirmation string `json:"confirmation"`
}

type removal struct {
	dataset model.Dataset
	ids     []uint
	whole   bool
	impact  Impact
}

func activeTransfers(db *gorm.DB, d model.Dataset) ([]transfer.Job, error) {
	var rows []transfer.Record
	q := db.Select("id", "job").Where("state IN ?", []string{"preparing", "pending", "waiting", "running", "paused", "verifying", "failed"})
	if d.Visibility == model.DatasetPrivate {
		q = q.Where("owner_id = ?", d.OwnerID)
	}
	if q.Find(&rows).Error != nil {
		return nil, errUnavailable
	}
	var jobs []transfer.Job
	for _, row := range rows {
		j := row.Job
		j.ID = row.ID
		if j.Kind == "dataset" && j.Visibility == string(d.Visibility) && (j.State != "failed" || j.ExpiresAt != nil) {
			jobs = append(jobs, j)
		}
	}
	return jobs, nil
}

func (v Viewer) inspect(db *gorm.DB, datasetID, versionID uint) (removal, error) {
	var op removal
	if datasetID == 0 || db.First(&op.dataset, datasetID).Error != nil || !v.manages(op.dataset) {
		return op, ErrAccess
	}
	d := op.dataset
	var versions []model.DatasetVersion
	if db.Omit("Manifest").Where("dataset_id = ?", datasetID).Order("id").Find(&versions).Error != nil {
		return op, errUnavailable
	}
	mounts, err := v.mounts(db, d.Visibility, nil)
	if err != nil {
		return op, err
	}
	seen := map[uint]bool{}
	for _, version := range versions {
		if version.InPlacePath != "" {
			return op, ErrAccess
		}
		if versionID != 0 && version.ID != versionID {
			continue
		}
		if version.StorageMove != "" {
			return op, errInUse
		}
		if version.OwnerID != d.OwnerID || version.Visibility != d.Visibility {
			return op, ErrAccess
		}
		op.ids = append(op.ids, version.ID)
		op.impact.Size += version.Size
		for _, m := range mounts[version.Reference()] {
			seen[m.ID] = true
		}
	}
	if len(op.ids) == 0 {
		return op, ErrAccess
	}
	op.whole = len(op.ids) == len(versions)
	op.impact.Mounts = len(seen)
	op.impact.Versions = len(op.ids)
	if db.Model(&model.DatasetReview{}).Where("version_id IN ? AND status IN ?", op.ids, openReviews).Count(&op.impact.Reviews).Error != nil {
		return op, errUnavailable
	}
	jobs, err := activeTransfers(db, d)
	if err != nil {
		return op, err
	}
	for _, j := range jobs {
		// Initial deliveries have no resource ID. Keep the receipt mountable
		// until the transfer controller acknowledges the new version.
		_, delivering := slices.BinarySearch(op.ids, deliveryID(j.ID))
		_, inherited := slices.BinarySearch(op.ids, j.BaseVersionID)
		if delivering || inherited || op.whole && j.ResourceID == strconv.FormatUint(uint64(d.ID), 10) {
			op.impact.Transfers++
		}
	}
	// Bind the second request to the exact version set shown to this viewer.
	op.impact.Confirmation = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(v.ID, "/", d.ID, "/", versionID, "/", op.ids, "/", op.impact))))
	return op, nil
}

func (v Viewer) Impact(ctx context.Context, datasetID, versionID uint) (Impact, error) {
	op, err := v.inspect(global.GVA_DB.WithContext(ctx), datasetID, versionID)
	return op.impact, err
}

func (v Viewer) Delete(ctx context.Context, datasetID, versionID uint, confirmation string) error {
	return v.deleteChecked(ctx, datasetID, versionID, confirmation, nil)
}

// DeleteDuplicate reuses the normal impact and tombstone protocol. Recheck
// both participants in the transaction that retires the redundant version.
func (v Viewer) DeleteDuplicate(ctx context.Context, datasetID, versionID uint, confirmation string, guard func(*gorm.DB) error) error {
	if !v.Admin || versionID == 0 || guard == nil {
		return ErrAccess
	}
	return v.deleteChecked(ctx, datasetID, versionID, confirmation, guard)
}

func (v Viewer) deleteChecked(ctx context.Context, datasetID, versionID uint, confirmation string, guard func(*gorm.DB) error) error {
	var op removal
	err := filemanager.WithDatasetMutation(func() error {
		return global.GVA_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var err error
			op, err = v.inspect(tx, datasetID, versionID)
			if err != nil {
				return err
			}
			if op.impact.Confirmation != confirmation {
				return errors.New("删除影响已变化，请重新确认")
			}
			if guard != nil {
				if err := guard(tx); err != nil {
					return err
				}
			}
			return op.retire(tx)
		})
	})
	if err != nil {
		return err
	}
	// Tombstone before unlink. The original ID can never be mounted or reused,
	// even if cleanup has to be repeated after a storage outage.
	if err := cleanup(global.GVA_DB.WithContext(context.WithoutCancel(ctx)), op.dataset, op.ids); err != nil {
		return errors.New("已移除数据集登记，文件清理未完成，请检查存储")
	}
	return nil
}

var errInUse = errors.New("存在挂载、进行中的传输或未结束的公开申请，无法删除")

// CheckPublicMove shares deletion's binding checks, including stopped instances.
func (v Viewer) CheckPublicMove(tx *gorm.DB, id uint) error {
	op, err := v.inspect(tx, id, 0)
	if err != nil {
		return err
	}
	if op.dataset.Visibility != model.DatasetPublic || op.impact.Mounts != 0 || op.impact.Transfers != 0 || op.impact.Reviews != 0 {
		return errInUse
	}
	return nil
}

func (op removal) retire(tx *gorm.DB) error {
	if op.impact.Mounts != 0 || op.impact.Transfers != 0 || op.impact.Reviews != 0 {
		return errInUse
	}
	result := tx.Model(&model.DatasetVersion{}).Where("id IN ?", op.ids).
		Updates(map[string]any{"retired_id": gorm.Expr("id"), "deleted_at": tx.NowFunc()})
	if result.Error != nil || result.RowsAffected != int64(len(op.ids)) {
		return errUnavailable
	}
	if op.dataset.Visibility == model.DatasetPublic && tx.Model(&model.DatasetReview{}).
		Where("public_version_id IN ? AND status = ?", op.ids, "approved").Update("status", "removed").Error != nil {
		return errUnavailable
	}
	if op.whole && tx.Delete(&op.dataset).Error != nil {
		return errUnavailable
	}
	return nil
}

// A tombstone with a manifest is a durable request to finish reclaiming files.
// Retry a bounded batch on the next visit even after a service restart.
var cleanupLock sync.Mutex

// A crash can leave the private files behind even when the owner never
// visits the private library again. Only committed tombstones authorize cleanup.
func retryPublicationCleanup(db *gorm.DB) {
	moved := db.Model(&model.DatasetReview{}).Select("version_id").
		Where("move_on_publish = ? AND status IN ?", true, []string{"approved", "removed"})
	var versions []model.DatasetVersion
	db.Unscoped().Select("id", "owner_id").Where("visibility = ? AND owner_id > 0 AND id IN (?)", model.DatasetPrivate, moved).
		Where("deleted_at IS NOT NULL AND manifest IS NOT NULL AND COALESCE(in_place_path, '') = ''").
		FindInBatches(&versions, 32, func(_ *gorm.DB, _ int) error {
			for _, v := range versions {
				_ = cleanup(db, model.Dataset{OwnerID: v.OwnerID, Visibility: model.DatasetPrivate}, []uint{v.ID})
			}
			return db.Statement.Context.Err()
		})
}

func retryCleanup(db *gorm.DB, visibility model.DatasetVisibility, owner uint) {
	var ids []uint
	if db.Unscoped().Model(&model.DatasetVersion{}).
		Where("owner_id = ? AND visibility = ? AND deleted_at IS NOT NULL AND manifest IS NOT NULL AND COALESCE(in_place_path, '') = ''", owner, visibility).
		Limit(32).Pluck("id", &ids).Error == nil && len(ids) > 0 {
		_ = cleanup(db, model.Dataset{Visibility: visibility, OwnerID: owner}, ids)
	}
}

func cleanup(db *gorm.DB, d model.Dataset, ids []uint) error {
	cleanupLock.Lock()
	defer cleanupLock.Unlock()
	for _, id := range ids {
		var row model.DatasetVersion
		if err := db.Unscoped().Select("storage").Where("owner_id=? AND visibility=? AND deleted_at IS NOT NULL", d.OwnerID, d.Visibility).First(&row, id).Error; err != nil {
			return err
		}
		scope, err := filemanager.OpenDatasetStorage(d.Visibility, d.OwnerID, false, row.Storage)
		if err != nil {
			return err
		}
		err = scope.RemoveDatasetVersion(id)
		scope.Close()
		if err != nil {
			return err
		}
	}
	return db.Unscoped().Model(&model.DatasetVersion{}).Where("id IN ? AND deleted_at IS NOT NULL", ids).Update("manifest", nil).Error
}
