package instance

import (
	"context"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
)

// The dedicated XFS filesystem bounds all users and all staging files together.
// Private collections also have an independent per-account ceiling.
func SSDCapacity(ctx context.Context, kind string, owner uint) (int64, int64, uint64, error) {
	id := projectID(kind, owner)
	if ctx.Err() != nil || id == 0 || !quotaEnabled() || !unlimitedLibrary(kind) || !filemanager.SSDReady() {
		return 0, 0, 0, ErrStorageQuota
	}
	root, err := filemanager.OpenWorkspace(filemanager.SSDRoot)
	if err != nil {
		return 0, 0, 0, err
	}
	defer root.Close()
	free, dev, err := root.TransferSpace()
	if err != nil {
		return 0, 0, 0, err
	}
	if kind == "public" {
		return free, free, dev, nil
	}
	limit, used, err := root.ProjectQuota(id, 0)
	if err != nil || limit != 512 {
		_, used, err = root.ProjectQuota(id, 512)
	}
	if err != nil {
		return 0, 0, 0, err
	}
	return transferRemaining(512, used), free, dev, nil
}

func SSDTarget(ctx context.Context, kind string, owner uint) (*filemanager.Scope, error) {
	if _, _, _, err := SSDCapacity(ctx, kind, owner); err != nil {
		return nil, err
	}
	scope, err := filemanager.OpenDatasetStorage(model.DatasetVisibility(kind), owner, true, "ssd")
	if err != nil {
		return nil, err
	}
	if err = scope.BindProject(projectID(kind, owner), true); err != nil {
		scope.Close()
		return nil, err
	}
	return scope, nil
}
