package instance

import (
	"context"
	"fmt"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
)

var ErrTransferQuotaDisabled = fmt.Errorf("未启用项目硬配额: %w", ErrStorageQuota)
var ErrTransferQuotaUnset = fmt.Errorf("未设置存储额度: %w", ErrStorageQuota)

func transferRemaining(limitGiB int64, used uint64) int64 {
	total := uint64(limitGiB) << 30
	if used >= total {
		return 0
	}
	return int64(total - used)
}

// TransferCapacity checks the filesystem project without opening or creating
// a collection. The owner may have a default limit but no project yet.
func TransferCapacity(ctx context.Context, kind string, owner uint) (quota int64, disk int64, device uint64, err error) {
	id := projectID(kind, owner)
	if !quotaEnabled() {
		return 0, 0, 0, ErrTransferQuotaDisabled
	}
	if id == 0 {
		return 0, 0, 0, ErrStorageQuota
	}
	storageMu.Lock()
	defer storageMu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, 0, 0, err
	}
	db := global.GVA_DB.WithContext(ctx).Where("kind = ? AND owner_id IN ?", kind, []uint{0, owner})
	l, err := storageLimits(db)
	if err != nil {
		return 0, 0, 0, ErrStorageQuota
	}
	limit := l.usage(kind, owner).LimitGiB
	if limit == 0 {
		return 0, 0, 0, ErrTransferQuotaUnset
	}
	root, err := filemanager.OpenWorkspace(storageRoot(kind))
	if err != nil {
		return 0, 0, 0, ErrStorageQuota
	}
	defer root.Close()
	actual, used, err := root.ProjectQuota(id, 0)
	if err != nil || actual != limit {
		// As in PrepareStorageWrite, apply the configured limit and require
		// kernel accounting, enforcement and an exact read-back before admission.
		actual, used, err = root.ProjectQuota(id, limit)
		if err != nil || actual != limit {
			return 0, 0, 0, ErrStorageQuota
		}
	}
	disk, device, err = root.TransferSpace()
	if err != nil {
		return 0, 0, 0, ErrStorageQuota
	}
	return transferRemaining(actual, used), disk, device, nil
}

// TransferTarget opens an authorized destination after approval. The caller
// verifies public-library approval and supplies the authenticated private
// owner. Public projects have no personal owner.
func TransferTarget(ctx context.Context, kind string, owner, directoryID uint) (*filemanager.Scope, error) {
	if !quotaEnabled() || projectID(kind, owner) == 0 {
		return nil, ErrStorageQuota
	}
	if (kind == "workspace") != (directoryID != 0) {
		return nil, ErrWorkDirectoryAccess
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if kind == "workspace" {
		scope, err := OpenWorkDirectory(ctx, directoryID, owner, false)
		if err != nil {
			return nil, err
		}
		if scope.PersonalOwner() != runtimeIDBase+int(owner) {
			scope.Close()
			return nil, ErrWorkDirectoryAccess
		}
		if err := RequireWorkspaceWrite(ctx, scope, false); err != nil {
			scope.Close()
			return nil, err
		}
		return scope, nil
	}
	if kind == "private" {
		var user system.SysUser
		if err := global.GVA_DB.WithContext(ctx).Select("id").Where("enable = 1").First(&user, owner).Error; err != nil {
			return nil, filemanager.ErrRestricted
		}
	}
	visibility := model.DatasetVisibility(kind)
	scope, err := filemanager.OpenDatasets(visibility, owner, true)
	if err != nil {
		return nil, err
	}
	if err := RequireDatasetWrite(ctx, scope, visibility, owner, false); err != nil {
		scope.Close()
		return nil, err
	}
	scope.CheckDirectoryMutation(func(directory string) error { return CheckDatasetDirectory(ctx, directory) })
	return scope, nil
}
