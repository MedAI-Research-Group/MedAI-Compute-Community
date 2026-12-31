package modellibrary

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func Collection(visibility string, owner uint) (string, error) {
	if visibility != "private" && visibility != "public" || (visibility == "public") != (owner == 0) {
		return "", ErrDenied
	}
	scope, err := filemanager.OpenDatasets(instance.DatasetVisibility(visibility), owner, false)
	if err != nil {
		return "", ErrStorage
	}
	defer scope.Close()
	return scope.LibraryRoot(), nil
}

func versionPath(m Model, v Version) (string, error) {
	if v.ModelID != m.ID || v.Directory != v.TaskKey || !validDirectory(v.Directory) {
		return "", ErrContent
	}
	collection, err := Collection(m.Visibility, m.OwnerID)
	if err != nil {
		return "", err
	}
	directory := filepath.Join(collection, ".models", v.Directory)
	return directory, verifyRoot(directory)
}

func validDirectory(name string) bool {
	return filemanager.ValidModelDirectory(name)
}

// CheckPublicMove includes stopped instances and bindings owned by other users.
// The caller holds the version rows through the catalog switch.
func CheckPublicMove(db *gorm.DB, ids []uint) error {
	refs, err := references(db, 0, true)
	if err != nil {
		return ErrStorage
	}
	for _, id := range ids {
		if len(refs[fmt.Sprint(id)]) != 0 {
			return Message("仍有实例挂载该模型，请先解除挂载")
		}
	}
	return nil
}

func loadVersion(db *gorm.DB, id uint) (Model, Version, error) {
	var m Model
	var v Version
	if id == 0 || db.Clauses(clause.Locking{Strength: "UPDATE"}).First(&v, id).Error != nil || db.First(&m, v.ModelID).Error != nil {
		return m, v, ErrDenied
	}
	return m, v, nil
}

// ResolveMounts runs inside instance admission's transaction. A version row
// remains locked until the instance's binding is visible to deletion checks.
func ResolveMounts(db *gorm.DB, owner uint, ids []uint) ([]instance.DatasetMount, error) {
	return resolveMounts(db, owner, ids, false)
}

func PrepareMounts(db *gorm.DB, owner uint, ids []uint) ([]instance.DatasetMount, error) {
	return resolveMounts(db, owner, ids, true)
}

func resolveMounts(db *gorm.DB, owner uint, ids []uint, prepare bool) ([]instance.DatasetMount, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if owner == 0 {
		return nil, ErrDenied
	}
	mounts := make([]instance.DatasetMount, 0, len(ids))
	seen := map[uint]bool{}
	for _, id := range ids {
		m, v, err := loadVersion(db, id)
		if err != nil || seen[id] || m.Visibility == "private" && m.OwnerID != owner {
			return nil, fmt.Errorf("模型版本 #%d 不可用或重复，请核对归属和权限", id)
		}
		seen[id] = true
		dir, err := versionPath(m, v)
		if err != nil || verifyMount(db.Statement.Context, dir, v) != nil {
			return nil, fmt.Errorf("模型版本 #%d 文件或读取权限已变化，请修复原版本", id)
		}
		if prepare && m.Visibility == "private" {
			scope, err := filemanager.OpenDatasets(instance.DatasetPrivate, owner, false)
			if err != nil {
				return nil, ErrStorage
			}
			files := make([]filemanager.TransferFile, len(v.Files))
			for i, f := range v.Files {
				files[i] = filemanager.TransferFile{Path: f.Path, Size: f.Size, SHA256: f.SHA256}
			}
			dir, err = scope.PrepareLiveMount(db.Statement.Context, ".models/"+v.Directory, id, files)
			scope.Close()
			if err != nil {
				return nil, Message("无法准备模型自动同步目录，请检查私有存储配额")
			}
		}
		mounts = append(mounts, instance.DatasetMount{Visibility: instance.DatasetVisibility(m.Visibility), Reference: fmt.Sprint(id), Source: dir, Target: v.target(m)})
	}
	return mounts, nil
}

func grantRead(dir string) error {
	return filepath.WalkDir(dir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			return ErrContent
		}
		return filemanager.GrantModelRead(name, entry.IsDir())
	})
}

func verifyMount(ctx context.Context, dir string, v Version) error {
	total, err := ValidateManifest(v.Files)
	if err != nil || total != v.Size {
		return ErrContent
	}
	for _, f := range v.Files {
		if f.SHA256 == "" {
			return ErrContent
		}
	}
	if _, err = VerifyDirectory(ctx, dir, v.Files); err != nil {
		return err
	}
	return filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !filemanager.ModelReadable(name, info) {
			return ErrDenied
		}
		return nil
	})
}

func references(db *gorm.DB, viewer uint, all bool) (map[string][]Reference, error) {
	var rows []instance.Instance
	q := db.Select("id", "name", "user_id", "model_mounts").Where("model_mounts IS NOT NULL")
	if !all {
		q = q.Where("user_id = ?", viewer)
	}
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	refs := map[string][]Reference{}
	for _, i := range rows {
		ref := Reference{ID: i.ID}
		if i.Name != nil {
			ref.Name = *i.Name
		}
		seen := map[string]bool{}
		for _, mount := range i.ModelMounts {
			seen[mount.Reference] = true
			if i.UserId != nil && *i.UserId > 0 {
				ids, err := filemanager.LiveVersions(uint(*i.UserId), mount, true)
				if err != nil {
					return nil, ErrStorage
				}
				for _, id := range ids {
					seen[fmt.Sprint(id)] = true
				}
			}
		}
		for key := range seen {
			refs[key] = append(refs[key], ref)
		}
	}
	return refs, nil
}

func List(db *gorm.DB, owner uint, admin bool) ([]Model, error) {
	models := []Model{}
	if owner == 0 {
		return nil, ErrDenied
	}
	const visible = "(visibility = 'public' AND owner_id = 0) OR (visibility = 'private' AND owner_id = ?)"
	if err := db.Where(visible, owner).Order("id DESC").Find(&models).Error; err != nil || len(models) == 0 {
		return models, err
	}
	byID := map[uint]*Model{}
	ids := make([]uint, 0, len(models))
	for i := range models {
		byID[models[i].ID] = &models[i]
		ids = append(ids, models[i].ID)
	}
	var versions []Version
	// Recheck visibility in the version query if a move committed after the first read.
	current := db.Model(&Model{}).Select("id").Where(visible, owner)
	if err := db.Where("model_id IN ? AND model_id IN (?)", ids, current).Order("ready_at DESC, id DESC").Find(&versions).Error; err != nil {
		return nil, err
	}
	refs, err := references(db, owner, admin)
	if err != nil {
		return nil, err
	}
	var reviews []Review
	if err = db.Select("version_id", "status", "reason").Where("owner_id = ?", owner).Order("id").Find(&reviews).Error; err != nil {
		return nil, err
	}
	latest := map[uint]Review{}
	for _, r := range reviews {
		latest[r.VersionID] = r
	}
	for _, v := range versions {
		m := byID[v.ModelID]
		v.MountPath = v.target(*m)
		v.Instances = refs[fmt.Sprint(v.ID)]
		if v.Instances == nil {
			v.Instances = []Reference{}
		}
		if m.Visibility == "public" {
			v.Training = nil
		} else if r, ok := latest[v.ID]; ok {
			v.ReviewStatus = r.Status
			v.ReviewActive = slices.Contains(activeReviewStates, r.Status)
			v.ReviewReason = r.Reason
		}
		m.Versions = append(m.Versions, v)
	}
	return slices.DeleteFunc(models, func(m Model) bool { return len(m.Versions) == 0 }), nil
}

type UploadCheck func(*gorm.DB, uint, map[string]bool) (bool, error)

type removal struct {
	pending []Version
}

// Hold the same row locks as admission and review submission. Both ordinary
// removal and publication unlink files only after their transaction commits.
func (op *removal) retire(tx *gorm.DB, owner uint, admin bool, modelID, versionID uint, uploading UploadCheck, expected ...uint) error {
	var m Model
	if modelID == 0 || tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&m, modelID).Error != nil ||
		m.Visibility == "public" && !admin || m.Visibility == "private" && m.OwnerID != owner {
		return ErrDenied
	}
	var versions []Version
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("model_id = ?", modelID).Order("id").Find(&versions).Error; err != nil {
		return err
	}
	if versionID == 0 {
		slices.Sort(expected)
		if len(versions) != len(expected) {
			return Message("模型版本已变化，请刷新后重新确认")
		}
		for i, v := range versions {
			if v.ID != expected[i] {
				return Message("模型版本已变化，请刷新后重新确认")
			}
		}
	}
	whole := versionID == 0 || len(versions) == 1
	keys := make(map[string]bool)
	for _, v := range versions {
		if versionID == 0 || v.ID == versionID {
			keys[v.TaskKey] = true
			keys[fmt.Sprintf("version-%d", v.ID)] = true
		}
	}
	var deletingModel uint
	if whole {
		deletingModel = modelID
	}
	busy, err := uploading(tx, deletingModel, keys)
	if err != nil {
		return err
	}
	if busy {
		return Message("尚有新版本传输未结束，请先处理传输任务")
	}
	refs, err := references(tx, owner, true)
	if err != nil {
		return err
	}
	for _, v := range versions {
		if versionID != 0 && v.ID != versionID {
			continue
		}
		if len(refs[fmt.Sprint(v.ID)]) > 0 {
			return Message("运行中或已停止的实例仍在引用该模型版本")
		}
		var n int64
		if err = tx.Model(&Review{}).Where("version_id = ? AND status IN ?", v.ID, activeReviewStates).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return Message("请先完成公开审核、重试或终止发布")
		}
		if _, err := versionPath(m, v); err != nil {
			return err
		}
		if m.Visibility == "public" {
			if err := tx.Model(&Review{}).Where("published_id = ? AND status = ?", v.ID, "published").Update("status", "removed").Error; err != nil {
				return err
			}
		}
		v.CleanupPool, v.CleanupOwner = m.Visibility, m.OwnerID
		res := tx.Model(&v).Updates(map[string]any{"retired_id": v.ID, "cleanup_pool": v.CleanupPool, "cleanup_owner": v.CleanupOwner, "deleted_at": tx.NowFunc()})
		if res.Error != nil || res.RowsAffected != 1 {
			return ErrStorage
		}
		op.pending = append(op.pending, v)
	}
	if len(op.pending) == 0 {
		return ErrDenied
	}
	if whole {
		return tx.Delete(&m).Error
	}
	return nil
}

func Remove(db *gorm.DB, owner uint, admin bool, modelID, versionID uint, uploading UploadCheck, expected ...uint) error {
	var op removal
	remove := func(tx *gorm.DB) error {
		return op.retire(tx, owner, admin, modelID, versionID, uploading, expected...)
	}
	// Serialize with transfer submission so a new version cannot enter
	// approval between the outstanding-task check and deleting the model.
	err := filemanager.WithDatasetMutation(func() error { return db.Transaction(remove) })
	if err != nil {
		return err
	}
	if !cleanupVersions(db.WithContext(context.WithoutCancel(db.Statement.Context)), op.pending) {
		return Message("版本已下架，部分文件清理未完成，系统将自动重试")
	}
	return nil
}

// Task and review directories have globally unique, never-reused names.
// Persist their scope before deleting the parent model, and acknowledge each
// unlink independently so a single offline collection cannot block the rest.
func cleanupVersions(db *gorm.DB, rows []Version) bool {
	ok := true
	for _, v := range rows {
		root, err := Collection(v.CleanupPool, v.CleanupOwner)
		store := filepath.Join(root, ".models")
		if err == nil && v.CleanupPool == "private" {
			var scope *filemanager.Scope
			scope, err = filemanager.OpenDatasets(instance.DatasetPrivate, v.CleanupOwner, false)
			if err == nil {
				err = scope.RemoveLiveMount(".models", v.ID)
				scope.Close()
			}
		}
		if err != nil || !validDirectory(v.Directory) || v.Directory != v.TaskKey || verifyRoot(store) != nil || os.RemoveAll(filepath.Join(store, v.Directory)) != nil {
			ok = false
			continue
		}
		if db.Unscoped().Model(&Version{}).Where("id = ? AND deleted_at IS NOT NULL", v.ID).Updates(map[string]any{"cleanup_pool": "", "cleanup_owner": 0}).Error != nil {
			ok = false
		}
	}
	return ok
}

func RunCleanup(ctx context.Context, db *gorm.DB) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for ctx.Err() == nil {
		ProcessCleanup(ctx, db)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// ProcessCleanup performs one bounded-memory pass, including on startup.
func ProcessCleanup(ctx context.Context, db *gorm.DB) {
	db = db.WithContext(ctx)
	var after uint
	for ctx.Err() == nil {
		var rows []Version
		err := db.Unscoped().Select("id", "directory", "task_key", "cleanup_pool", "cleanup_owner").Where("deleted_at IS NOT NULL AND cleanup_pool IN ? AND id > ?", []string{"public", "private"}, after).Order("id").Limit(32).Find(&rows).Error
		if err != nil || len(rows) == 0 {
			break
		}
		cleanupVersions(db, rows)
		after = rows[len(rows)-1].ID
	}
}
