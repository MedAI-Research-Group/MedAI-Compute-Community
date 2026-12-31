package instance

import (
	"context"
	"errors"
	"slices"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"gorm.io/gorm"
)

func ownedMounts(db *gorm.DB, owner uint) ([]model.Instance, error) {
	var rows []model.Instance
	err := db.Select("dataset_mounts", "model_mounts").Where("user_id = ?", owner).Find(&rows).Error
	return rows, err
}

// Serialize membership changes with provisioning and removal, including
// stopped containers. Sessions and running workloads need no Docker calls.
func SyncLibraryAppend(ctx context.Context, scope *filemanager.Scope, owner uint, kind, dest string, base, next uint, files []filemanager.TransferFile) error {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	rows, err := ownedMounts(global.GVA_DB.WithContext(ctx), owner)
	if err != nil {
		return err
	}
	var mounts []model.DatasetMount
	for _, row := range rows {
		switch kind {
		case "dataset":
			mounts = append(mounts, row.DatasetMounts...)
		case "model":
			mounts = append(mounts, row.ModelMounts...)
		default:
			return filemanager.ErrRestricted
		}
	}
	if len(mounts) == 0 {
		return nil
	}
	return scope.SyncLiveMounts(ctx, dest, base, next, files, mounts)
}

// Caller holds provisionMu. A later explicit mount of a historical version
// starts at the original snapshot once its last subscriber is gone.
func releaseUnusedViews(db *gorm.DB, inst model.Instance) error {
	if inst.UserId == nil || *inst.UserId <= 0 {
		return nil
	}
	owner := uint(*inst.UserId)
	rows, err := ownedMounts(db, owner)
	if err != nil {
		return err
	}
	used := map[string]bool{}
	for _, row := range rows {
		for _, m := range slices.Concat(row.DatasetMounts, row.ModelMounts) {
			used[m.Source] = true
		}
	}
	for _, m := range slices.Concat(inst.DatasetMounts, inst.ModelMounts) {
		if !used[m.Source] && m.Visibility == model.DatasetPrivate {
			storage := "hdd"
			if filemanager.IsSSDPath(m.Source) {
				storage = "ssd"
			}
			scope, e := filemanager.OpenDatasetStorage(model.DatasetPrivate, owner, false, storage)
			if e != nil {
				return e
			}
			err = errors.Join(err, scope.ReleaseLiveMount(m))
			scope.Close()
		}
	}
	return err
}
