package instance

import (
	"context"
	"errors"
	"io/fs"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"go.uber.org/zap"
)

const (
	usageCacheDuration = 5 * time.Minute
	usageScanTimeout   = 30 * time.Second
	usageBatchTimeout  = 2 * time.Minute
	usageScanBatch     = 12
)

var usageScanMu sync.Mutex

func measureDirectory(ctx context.Context, path string) (uint64, error) {
	storage, name, err := openWorkDirectoryStorage(path)
	if err != nil {
		return 0, err
	}
	defer storage.Close()
	usage, err := storage.Usage(ctx, name)
	// Running jobs may remove a file between ReadDir and stat. Retry once
	// within the original deadline without accepting a partial count.
	if errors.Is(err, fs.ErrNotExist) && ctx.Err() == nil {
		usage, err = storage.Usage(ctx, name)
	}
	return usage.DiskBytes, err
}

// Only return fixed messages. Filesystem errors can contain private paths.
func measurementError(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "扫描超时"
	case errors.Is(err, fs.ErrNotExist):
		return "目录或文件不存在"
	case errors.Is(err, fs.ErrPermission), errors.Is(err, filemanager.ErrRestricted), errors.Is(err, filemanager.ErrSymlink):
		return "访问受限"
	case errors.Is(err, ErrWorkDirectoryUnavailable):
		return "目录不可用"
	default:
		return "读取失败"
	}
}

func ScanWorkDirectoryUsage(ctx context.Context) error {
	if !usageScanMu.TryLock() {
		return nil
	}
	defer usageScanMu.Unlock()
	ctx, cancelBatch := context.WithTimeout(ctx, usageBatchTimeout)
	defer cancelBatch()
	deadline, _ := ctx.Deadline()
	db := global.GVA_DB.WithContext(ctx)
	var directories []instanceModel.WorkDirectory
	if err := db.Select("id", "path", "disk_bytes", "measured_at", "last_success_at").
		Where("measured_at IS NULL OR measured_at < ? OR (disk_bytes IS NULL AND measurement_error IS NULL)", time.Now().Add(-usageCacheDuration)).
		Order("CASE WHEN measured_at IS NULL THEN 0 ELSE 1 END, measured_at, id").Limit(usageScanBatch).
		Find(&directories).Error; err != nil {
		return err
	}
	for _, dir := range directories {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Leave the remaining rows eligible for the next tick instead of
		// starting a scan with a truncated deadline.
		if time.Until(deadline) < usageScanTimeout+time.Second {
			break
		}
		start := time.Now()
		scanCtx, cancel := context.WithTimeout(ctx, usageScanTimeout)
		size, err := measureDirectory(scanCtx, dir.Path)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		now := time.Now()
		updates := map[string]any{"measured_at": now, "measurement_error": ""}
		if err == nil {
			updates["disk_bytes"] = size
			updates["last_success_at"] = now
		} else {
			reason := measurementError(err)
			updates["measurement_error"] = reason
			// Rows measured before the upgrade have no separate success timestamp.
			if dir.DiskBytes != nil && dir.LastSuccessAt == nil {
				updates["last_success_at"] = dir.MeasuredAt
			}
			global.GVA_LOG.Warn("工作目录测量失败", zap.Uint("directoryId", dir.ID),
				zap.String("reason", reason), zap.Duration("elapsed", now.Sub(start)))
		}
		if err := db.Model(&dir).Where("path = ?", dir.Path).UpdateColumns(updates).Error; err != nil {
			return err
		}
	}
	return nil
}
