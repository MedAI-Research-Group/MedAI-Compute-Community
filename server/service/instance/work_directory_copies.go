package instance

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/audit"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

var (
	ErrWorkDirectoryName      = errors.New("请输入有效的副本名称，名称中不能包含路径分隔符或控制字符")
	ErrWorkDirectoryNameTaken = errors.New("工作目录名称已存在，请重新命名")
	activeCopyStates          = []string{instanceModel.WorkCopyQueued, instanceModel.WorkCopyRunning}
	copyWorkerActive          bool // protected by workDirectoryMu
)

func ListWorkDirectoryCopies(ctx context.Context) ([]instanceModel.WorkDirectoryCopy, error) {
	jobs := []instanceModel.WorkDirectoryCopy{}
	err := global.GVA_DB.WithContext(ctx).Order("id DESC").Find(&jobs).Error
	return jobs, err
}

func QueueWorkDirectoryCopy(ctx context.Context, id, userID uint, name string) (instanceModel.WorkDirectoryCopy, error) {
	job := instanceModel.WorkDirectoryCopy{}
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || len(name) > 255 || strings.ContainsAny(name, `/\`) ||
		strings.ContainsFunc(name, unicode.IsControl) {
		return job, ErrWorkDirectoryName
	}
	workDirectoryMu.Lock()
	defer workDirectoryMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	var dir instanceModel.WorkDirectory
	if err := db.First(&dir, id).Error; err != nil {
		return job, err
	}
	storage, _, err := openWorkDirectoryStorage(dir.Path)
	if err != nil {
		return job, errors.Join(ErrWorkDirectoryUnavailable, err)
	}
	storage.Close()
	if err := availableCopyName(db, name, 0); err != nil {
		return job, err
	}
	var requester system.SysUser
	if err := db.Select("username").First(&requester, userID).Error; err != nil {
		return job, err
	}
	job = instanceModel.WorkDirectoryCopy{
		SourceID: id, SourceName: dir.Name, DestinationName: name,
		DestinationPath: filepath.Join(filepath.Dir(dir.Path), workspaceCopyPrefix+uuid.NewString()),
		RequestedBy:     userID, RequesterName: requester.Username, Status: instanceModel.WorkCopyQueued,
	}
	if err := db.Create(&job).Error; err != nil {
		return job, err
	}
	startWorkDirectoryCopies(global.GVA_DB)
	return job, nil
}

func availableCopyName(db *gorm.DB, name string, jobID uint) error {
	var count int64
	if err := db.Model(&instanceModel.WorkDirectory{}).Where("LOWER(name) = LOWER(?)", name).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		if err := db.Model(&instanceModel.WorkDirectoryCopy{}).
			Where("LOWER(destination_name) = LOWER(?) AND status IN ? AND id <> ?", name, activeCopyStates, jobID).
			Count(&count).Error; err != nil {
			return err
		}
	}
	if count != 0 {
		return ErrWorkDirectoryNameTaken
	}
	return nil
}

func ProcessWorkDirectoryCopies() {
	workDirectoryMu.Lock()
	defer workDirectoryMu.Unlock()
	startWorkDirectoryCopies(global.GVA_DB)
}

// startWorkDirectoryCopies is called with workDirectoryMu held. Only one job copies files at a time.
func startWorkDirectoryCopies(db *gorm.DB) {
	if copyWorkerActive {
		return
	}
	copyWorkerActive = true
	go runWorkDirectoryCopies(db)
}

func runWorkDirectoryCopies(db *gorm.DB) {
	workDirectoryMu.Lock()
	defer func() {
		copyWorkerActive = false
		workDirectoryMu.Unlock()
	}()
	// Running records left by a previous worker reference unpublished directories.
	var interrupted []instanceModel.WorkDirectoryCopy
	if err := db.Where("status = ?", instanceModel.WorkCopyRunning).Find(&interrupted).Error; err != nil {
		global.GVA_LOG.Error("查找中断的工作目录复制失败", zap.Error(err))
		return
	}
	for _, job := range interrupted {
		if err := failWorkDirectoryCopy(db, job, "复制已中断，请重试", true); err != nil {
			global.GVA_LOG.Error("处理已中断的目录复制失败", zap.Uint("copyId", job.ID), zap.Error(err))
			return
		}
	}
	for {
		var job instanceModel.WorkDirectoryCopy
		next := db.Where("status = ?", instanceModel.WorkCopyQueued).Order("id").Limit(1).Find(&job)
		if next.Error == nil && next.RowsAffected == 0 {
			return
		}
		err := next.Error
		if err == nil {
			err = db.Model(&job).Update("status", instanceModel.WorkCopyRunning).Error
		}
		if err != nil {
			global.GVA_LOG.Error("启动工作目录复制失败", zap.Error(err))
			return
		}
		workDirectoryMu.Unlock()
		created, copyErr := copyWorkDirectoryFiles(db, job)
		workDirectoryMu.Lock()
		if copyErr == nil {
			copyErr = completeWorkDirectoryCopy(db, job)
		}
		if copyErr != nil {
			reason, _ := filemanager.StorageFailure(copyErr)
			if errors.Is(copyErr, ErrStorageQuota) {
				reason = "storage_quota_unavailable"
			}
			if reason != "" {
				var source instanceModel.WorkDirectory
				db.Select("owner_id").First(&source, job.SourceID)
				if err := audit.RecordSystem(system.ComputeEvent{Action: "storage.copy", Policy: "storage.copy.v1", OwnerID: value(source.OwnerID), Target: fmt.Sprintf("copy/%d", job.ID), Result: "denied", Reason: reason}); err != nil {
					global.GVA_LOG.Error("复制拒绝审计失败", zap.Error(err))
				}
			}
			global.GVA_LOG.Warn("复制工作目录失败", zap.Uint("copyId", job.ID), zap.Error(copyErr))
			// A publication error can be ambiguous. Confirm the committed state before cleanup.
			if err := failWorkDirectoryCopy(db, job, copyFailureMessage(copyErr), created); err != nil {
				global.GVA_LOG.Error("保存目录复制结果失败", zap.Uint("copyId", job.ID), zap.Error(err))
				return
			}
		}
	}
}

func copyWorkDirectoryFiles(db *gorm.DB, job instanceModel.WorkDirectoryCopy) (created bool, err error) {
	var source instanceModel.WorkDirectory
	if err := db.First(&source, job.SourceID).Error; err != nil {
		return false, err
	}
	scope, err := openAuthorizedWorkDirectory(source, job.RequestedBy, true)
	if err != nil {
		return false, err
	}
	defer scope.Close()
	storage, name, err := openWorkDirectoryStorage(job.DestinationPath)
	if err != nil {
		return false, err
	}
	defer storage.Close()
	if err := storage.Create(name); err != nil {
		return false, err
	}
	destination, err := storage.Open(name)
	if err != nil {
		return true, err
	}
	defer destination.Close()
	owner := value(source.OwnerID)
	if err := requireStorage(context.Background(), destination, "workspace", owner, true, source.RuntimeID == nil || legacyAdminStorage(context.Background(), owner)); err != nil {
		return true, err
	}
	return true, scope.CopyContents(destination)
}

func completeWorkDirectoryCopy(db *gorm.DB, job instanceModel.WorkDirectoryCopy) error {
	return db.Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		// Take SQLite's write lock before reading the names or source.
		// Completion and its directory become visible together on commit.
		completion := tx.Model(&instanceModel.WorkDirectoryCopy{}).
			Where("id = ? AND status = ?", job.ID, instanceModel.WorkCopyRunning).
			Updates(map[string]any{"status": instanceModel.WorkCopyCompleted, "finished_at": now})
		if completion.Error != nil {
			return completion.Error
		}
		if completion.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		if err := availableCopyName(tx, job.DestinationName, job.ID); err != nil {
			return err
		}
		var source instanceModel.WorkDirectory
		if err := tx.First(&source, job.SourceID).Error; err != nil {
			return err
		}
		dir := instanceModel.WorkDirectory{
			Name: job.DestinationName, Path: job.DestinationPath, OwnerID: source.OwnerID, RuntimeID: source.RuntimeID, NodeID: source.NodeID, IdleSince: &now,
		}
		if err := tx.Create(&dir).Error; err != nil {
			return err
		}
		return tx.Model(&job).Update("destination_id", dir.ID).Error
	})
}

func failWorkDirectoryCopy(db *gorm.DB, job instanceModel.WorkDirectoryCopy, reason string, cleanup bool) error {
	var current instanceModel.WorkDirectoryCopy
	if err := db.First(&current, job.ID).Error; err != nil {
		return err
	}
	if current.Status != instanceModel.WorkCopyRunning {
		return nil
	}
	if cleanup {
		key, prefixed := strings.CutPrefix(filepath.Base(job.DestinationPath), workspaceCopyPrefix)
		if _, err := uuid.Parse(key); !prefixed || err != nil {
			return ErrWorkDirectoryUnavailable
		}
		if err := removeWorkDirectory(job.DestinationPath); err != nil {
			global.GVA_LOG.Error("清理未完成的工作目录副本失败", zap.Uint("copyId", job.ID), zap.Error(err))
			reason += "。未完成的副本清理失败，请检查存储权限"
		}
	}
	return db.Model(&current).Updates(map[string]any{
		"status": instanceModel.WorkCopyFailed, "message": reason, "finished_at": time.Now(),
	}).Error
}

func copyFailureMessage(err error) string {
	if _, message := filemanager.StorageFailure(err); message != "" {
		return message
	}
	switch {
	case errors.Is(err, ErrWorkDirectoryNameTaken):
		return err.Error()
	case errors.Is(err, ErrStorageQuota):
		return ErrStorageQuota.Error()
	case errors.Is(err, filemanager.ErrConflict):
		return "源文件在复制中发生变化，请重试"
	case errors.Is(err, filemanager.ErrNotFile):
		return "源目录包含不支持复制的特殊文件"
	case errors.Is(err, fs.ErrPermission), errors.Is(err, fs.ErrNotExist), errors.Is(err, ErrWorkDirectoryUnavailable):
		return "源目录或目标存储不可用，请检查目录和权限"
	default:
		return "复制失败，请检查工作目录和存储状态后重试"
	}
}
