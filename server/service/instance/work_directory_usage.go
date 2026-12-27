package instance

import (
	"context"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

const (
	usageCacheDuration = 5 * time.Minute
	usageScanTimeout   = 2 * time.Second
	usageScanBatch     = 12
)

var usageScanMu sync.Mutex

func ScanWorkDirectoryUsage(ctx context.Context) error {
	if !usageScanMu.TryLock() {
		return nil
	}
	defer usageScanMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	var directories []instanceModel.WorkDirectory
	if err := db.Select("id", "path").Where("measured_at IS NULL OR measured_at < ?", time.Now().Add(-usageCacheDuration)).
		Order("CASE WHEN measured_at IS NULL THEN 0 ELSE 1 END, measured_at, id").Limit(usageScanBatch).
		Find(&directories).Error; err != nil {
		return err
	}
	for _, dir := range directories {
		if err := ctx.Err(); err != nil {
			return err
		}
		updates := map[string]any{"disk_bytes": nil}
		if storage, name, err := openWorkDirectoryStorage(dir.Path); err == nil {
			scanCtx, cancel := context.WithTimeout(ctx, usageScanTimeout)
			usage, err := storage.Usage(scanCtx, name)
			cancel()
			storage.Close()
			if err == nil {
				updates["disk_bytes"] = usage.DiskBytes
			}
		}
		updates["measured_at"] = time.Now()
		if err := db.Model(&dir).UpdateColumns(updates).Error; err != nil {
			return err
		}
	}
	return nil
}
