package instance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"gorm.io/gorm"
)

var workDirectoryMu sync.Mutex

var (
	ErrWorkDirectoryUnavailable = errors.New("工作目录不可用，请检查存储位置和权限")
	ErrWorkDirectoryAccess      = errors.New("没有权限")
	ErrWorkDirectoryInUse       = errors.New("工作目录仍关联实例，无法永久删除")
	ErrWorkDirectoryCopying     = errors.New("工作目录有复制任务正在处理，无法永久删除")
	ErrWorkDirectoryChanged     = errors.New("目录名称或归属已变化，请刷新后确认")
	ErrWorkDirectoryOwner       = errors.New("请选择有效的归属账号")
	errWorkDirectoryMissing     = errors.New("此实例没有可登记的本地 /data 工作目录")
)

const workspaceCopyPrefix = ".medai-file-work-copy-"

func configuredWorkspaceRoot() string {
	configured := os.Getenv("EVAL_WORKSPACE_ROOT")
	if configured == "" {
		return ""
	}
	root, err := filepath.Abs(configured)
	if err != nil {
		return ""
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil || root == "/" {
		return ""
	}
	return root
}

func overlapsDatasetStorage(path string) bool {
	datasets := filemanager.DatasetRoot()
	if resolved, err := filepath.EvalSymlinks(datasets); err == nil {
		datasets = resolved
	}
	return isWithin(datasets, path) || isWithin(path, datasets)
}

func openWorkDirectoryStorage(path string) (*filemanager.WorkspaceStorage, string, error) {
	root, name := configuredWorkspaceRoot(), filepath.Base(path)
	if root == "" || filepath.Join(root, name) != path || overlapsDatasetStorage(path) ||
		(!strings.HasPrefix(name, workspaceContainerPrefix) && !strings.HasPrefix(name, workspaceCopyPrefix)) {
		return nil, "", ErrWorkDirectoryUnavailable
	}
	storage, err := filemanager.OpenWorkspaceStorage(root)
	return storage, name, err
}

func openWorkDirectory(path string) (*filemanager.Scope, error) {
	storage, name, err := openWorkDirectoryStorage(path)
	if err != nil {
		return nil, err
	}
	defer storage.Close()
	return storage.Open(name)
}

func removeWorkDirectory(path string) error {
	storage, name, err := openWorkDirectoryStorage(path)
	if err != nil {
		return err
	}
	defer storage.Close()
	return storage.Remove(name)
}

// RegisterWorkDirectories backfills local directories from the existing instance records.
func RegisterWorkDirectories(ctx context.Context) error {
	if configuredWorkspaceRoot() == "" {
		return nil
	}
	recoveryErr := recoverDirectoryReservations(ctx)
	workDirectoryMu.Lock()
	defer workDirectoryMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	var rows []instanceModel.Instance
	if err := db.Model(&instanceModel.Instance{}).
		Select("instance.*").Joins("JOIN compute_node ON compute_node.id = instance.node_id").
		Where("compute_node.docker_address = ? AND instance.work_directory_id IS NULL", localDockerAddress).
		Where("instance.container_name LIKE ? AND (instance.container_status IS NULL OR instance.container_status <> ?)", workspaceContainerPrefix+"%", "creating").
		Order("instance.id").Find(&rows).Error; err != nil {
		return err
	}
	for i := range rows {
		_, err := ensureInstanceWorkDirectory(db, &rows[i])
		if err != nil && !errors.Is(err, errWorkDirectoryMissing) && !errors.Is(err, ErrWorkDirectoryUnavailable) {
			return fmt.Errorf("登记实例 %d 的工作目录: %w", rows[i].ID, err)
		}
	}
	return recoveryErr
}

// ensureInstanceWorkDirectory also handles records that become verifiable after startup.
// Its callers serialize changes to directory associations with workDirectoryMu.
func ensureInstanceWorkDirectory(db *gorm.DB, inst *instanceModel.Instance) (result instanceModel.WorkDirectory, err error) {
	if inst.WorkDirectoryID != nil {
		err = db.First(&result, *inst.WorkDirectoryID).Error
		return result, err
	}
	if inst.NodeId == nil || inst.ContainerName == nil || value(inst.ContainerStatus) == "creating" {
		return result, errWorkDirectoryMissing
	}
	var node computenode.ComputeNode
	if err := db.Unscoped().Select("id", "docker_address").First(&node, *inst.NodeId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return result, errWorkDirectoryMissing
		}
		return result, err
	}
	if !usesWorkspaceStorage(&node, *inst.ContainerName) {
		return result, errWorkDirectoryMissing
	}
	path := workspaceDataPath(&node, *inst.ContainerName)
	if path == "" {
		return result, ErrWorkDirectoryUnavailable
	}
	storage, name, err := openWorkDirectoryStorage(path)
	if err != nil {
		return result, ErrWorkDirectoryUnavailable
	}
	defer storage.Close()
	scope, err := storage.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		return result, errWorkDirectoryMissing
	}
	if err != nil {
		// Keep the instance record so a temporary storage error cannot orphan the directory.
		return result, ErrWorkDirectoryUnavailable
	}
	scope.Close()
	err = db.Transaction(func(tx *gorm.DB) error {
		result, err = attachWorkDirectory(tx, inst, path)
		return err
	})
	return result, err
}

func attachWorkDirectory(tx *gorm.DB, inst *instanceModel.Instance, path string) (dir instanceModel.WorkDirectory, err error) {
	var ownerID *uint
	if value(inst.UserId) > 0 {
		var owner system.SysUser
		err := tx.Select("id").First(&owner, *inst.UserId).Error
		if err == nil {
			ownerID = &owner.ID
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return dir, err
		}
	}
	err = tx.Where("path = ?", path).First(&dir).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		name := strings.TrimSpace(value(inst.Name))
		if name == "" {
			name = filepath.Base(path)
		}
		dir = instanceModel.WorkDirectory{Name: name, Path: path, NodeID: uint(*inst.NodeId), OwnerID: ownerID}
		if err := tx.Create(&dir).Error; err != nil {
			return dir, err
		}
	} else if err != nil {
		return dir, err
	} else {
		// Older instance rows may describe the same local mount. Ambiguous ownership
		// stays with administrators until an owner is explicitly assigned.
		updates := map[string]any{"idle_since": nil}
		if !dir.OwnerAssigned && value(dir.OwnerID) != value(ownerID) {
			updates["owner_id"] = nil
			dir.OwnerID = nil
		}
		if err := tx.Model(&dir).Updates(updates).Error; err != nil {
			return dir, err
		}
	}
	attached := tx.Model(inst).Where("work_directory_id IS NULL").Update("work_directory_id", dir.ID)
	if attached.Error != nil {
		return dir, attached.Error
	}
	if attached.RowsAffected != 1 {
		return dir, fmt.Errorf("实例记录已变化，无法登记工作目录")
	}
	inst.WorkDirectoryID = &dir.ID
	return dir, nil
}

func detachWorkDirectory(tx *gorm.DB, id *uint) error {
	if id == nil {
		return nil
	}
	var count int64
	if err := tx.Model(&instanceModel.Instance{}).Where("work_directory_id = ?", *id).Count(&count).Error; err != nil || count != 0 {
		return err
	}
	return tx.Model(&instanceModel.WorkDirectory{}).Where("id = ?", *id).Update("idle_since", time.Now()).Error
}

func (instanceService *InstanceService) OpenInstanceWorkDirectory(ctx context.Context, id, userID uint, admin bool) (*filemanager.Scope, uint, error) {
	workDirectoryMu.Lock()
	defer workDirectoryMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	var inst instanceModel.Instance
	if err := db.First(&inst, id).Error; err != nil {
		if !admin && errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, 0, ErrWorkDirectoryAccess
		}
		return nil, 0, err
	}
	if !admin && value(inst.UserId) != int64(userID) {
		return nil, 0, ErrWorkDirectoryAccess
	}
	dir, err := ensureInstanceWorkDirectory(db, &inst)
	if err != nil {
		return nil, 0, err
	}
	scope, err := openAuthorizedWorkDirectory(dir, userID, admin)
	if err == nil {
		markUsed(id)
	}
	return scope, dir.ID, err
}

func OpenWorkDirectory(ctx context.Context, id, userID uint, admin bool) (*filemanager.Scope, error) {
	scope, err := openWorkDirectoryForCheck(ctx, id, userID, admin)
	if err == nil {
		var ids []uint
		if global.GVA_DB.WithContext(ctx).Model(&instanceModel.Instance{}).Where("work_directory_id = ?", id).Pluck("id", &ids).Error == nil {
			for _, instanceID := range ids {
				markUsed(instanceID)
			}
		}
	}
	return scope, err
}

func openWorkDirectoryForCheck(ctx context.Context, id, userID uint, admin bool) (*filemanager.Scope, error) {
	var dir instanceModel.WorkDirectory
	err := global.GVA_DB.WithContext(ctx).First(&dir, id).Error
	if !admin && errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrWorkDirectoryAccess
	}
	if err != nil {
		return nil, err
	}
	return openAuthorizedWorkDirectory(dir, userID, admin)
}

func matchesStoredID(stored int64, expected uint) bool {
	return stored >= 0 && uint64(stored) == uint64(expected)
}

func openAuthorizedWorkDirectory(dir instanceModel.WorkDirectory, userID uint, admin bool) (*filemanager.Scope, error) {
	if !admin && (userID == 0 || value(dir.OwnerID) != userID) {
		return nil, ErrWorkDirectoryAccess
	}
	// A restored association may already have an ID, bypassing ownership
	// reconciliation during backfill. Preserve explicit legacy assignments.
	if !admin && (!dir.OwnerAssigned || dir.RuntimeID != nil) {
		var attached []instanceModel.Instance
		err := global.GVA_DB.Select("user_id", "node_id").Where("work_directory_id = ?", dir.ID).Limit(2).Find(&attached).Error
		if err != nil || len(attached) > 1 || len(attached) == 1 &&
			(!matchesStoredID(value(attached[0].UserId), userID) || !matchesStoredID(value(attached[0].NodeId), dir.NodeID) || dir.IdleSince != nil) {
			return nil, ErrWorkDirectoryAccess
		}
	}
	scope, err := openWorkDirectory(dir.Path)
	if err != nil {
		return nil, errors.Join(ErrWorkDirectoryUnavailable, err)
	}
	if dir.RuntimeID == nil {
		// A lost association must not silently turn a personal directory into
		// a legacy one during startup backfill or partial restore.
		uid, gid, err := scope.WorkspaceOwner()
		if err != nil || isRuntimeID(uid) || isRuntimeID(gid) {
			scope.Close()
			return nil, ErrWorkDirectoryUnavailable
		}
	} else {
		db := global.GVA_DB
		identity, err := runtimeIdentity(db, value(dir.OwnerID))
		var stored instanceModel.RuntimeIdentity
		if err != nil || identity.UnixID != *dir.RuntimeID || db.First(&stored, identity.OwnerID).Error != nil ||
			stored != identity || scope.BindOwner(identity.UnixID) != nil {
			scope.Close()
			return nil, ErrWorkDirectoryUnavailable
		}
	}
	return scope, nil
}

type WorkDirectoryMember struct {
	ID       uint   `json:"id"`
	Username string `json:"username"`
	NickName string `json:"nickName"`
}

func workDirectoryMembers(db *gorm.DB) *gorm.DB {
	return db.Model(&system.SysUser{}).Where("enable = 1 AND authority_id IN ?",
		[]uint{system.MedAIAdminAuthority, system.MedAILegacyAuthority, system.MedAIMemberAuthority})
}

type workDirectoryInstance struct {
	ID          uint   `json:"id"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	DirectoryID uint   `json:"-"`
}

var ErrDirectoryOccupied = errors.New("工作目录已被占用，请删除关联实例后再复用")

func reusableDirectory(ctx context.Context, id, owner, node uint, admit bool) (instanceModel.WorkDirectory, error) {
	db := global.GVA_DB.WithContext(ctx)
	var dir instanceModel.WorkDirectory
	if db.Where("owner_id = ? AND node_id = ?", owner, node).First(&dir, id).Error != nil || dir.RuntimeID == nil {
		return dir, ErrWorkDirectoryUnavailable
	}
	var count int64
	if err := db.Model(&instanceModel.Instance{}).Where("work_directory_id = ?", id).Count(&count).Error; err != nil {
		return dir, err
	}
	if dir.IdleSince == nil || count != 0 {
		return dir, ErrDirectoryOccupied
	}
	scope, err := openAuthorizedWorkDirectory(dir, owner, false)
	if err != nil {
		return dir, ErrWorkDirectoryUnavailable
	}
	defer scope.Close()
	if admit {
		return dir, RequireWorkspaceWrite(ctx, scope, false)
	}
	// Listing candidates must never change kernel limits or project IDs.
	limits, err := storageLimits(db)
	if err != nil || !quotaEnabled() {
		return dir, ErrStorageQuota
	}
	root, err := filemanager.OpenWorkspace(storageRoot("workspace"))
	if err != nil {
		return dir, ErrStorageQuota
	}
	defer root.Close()
	project := projectID("workspace", owner)
	actual, _, err := root.ProjectQuota(project, 0)
	if err != nil || actual == 0 || actual != limits.usage("workspace", owner).LimitGiB ||
		!root.SameFilesystem(scope) || scope.BindProject(project, false) != nil {
		return dir, ErrStorageQuota
	}
	return dir, nil
}

type workDirectoryView struct {
	instanceModel.WorkDirectory
	NodeName  string                  `json:"nodeName"`
	OwnerName string                  `json:"ownerName,omitempty"`
	Reusable  bool                    `json:"reusable"`
	Copying   bool                    `json:"copying,omitempty"`
	Instances []workDirectoryInstance `json:"instances" gorm:"-"`
}

type WorkDirectoryList struct {
	Directories []workDirectoryView   `json:"directories"`
	Members     []WorkDirectoryMember `json:"members,omitempty"`
	DiskBytes   uint64                `json:"diskBytes"`
	Unmeasured  int                   `json:"unmeasured"`
}

func ListWorkDirectories(ctx context.Context, userID uint, admin bool) (result WorkDirectoryList, err error) {
	result.Directories = []workDirectoryView{}
	db := global.GVA_DB.WithContext(ctx)
	visibility := func(query *gorm.DB) *gorm.DB {
		if !admin {
			query = query.Where("work_directories.owner_id = ?", userID)
		}
		return query
	}
	columns := "work_directories.*, COALESCE(compute_node.name, '') AS node_name"
	query := visibility(db.Model(&instanceModel.WorkDirectory{})).
		Joins("LEFT JOIN compute_node ON compute_node.id = work_directories.node_id")
	if admin {
		columns += ", COALESCE(sys_users.username, '') AS owner_name, " +
			"EXISTS (SELECT 1 FROM work_directory_copies WHERE work_directory_copies.source_id = work_directories.id AND status IN ?) AS copying"
		query = query.Joins("LEFT JOIN sys_users ON sys_users.id = work_directories.owner_id AND sys_users.deleted_at IS NULL").
			Select(columns, activeCopyStates)
		if err = workDirectoryMembers(db).Select("id", "username", "nick_name").Order("username").Find(&result.Members).Error; err != nil {
			return result, err
		}
	} else {
		query = query.Select(columns)
	}
	if err = query.Order("work_directories.id DESC").Find(&result.Directories).Error; err != nil {
		return result, err
	}
	var instances []workDirectoryInstance
	linked := visibility(db.Model(&instanceModel.Instance{}))
	if !admin {
		linked = linked.Where("instance.user_id = ?", userID)
	}
	err = linked.
		Select("instance.id, COALESCE(instance.name, '') AS name, COALESCE(instance.container_status, '') AS status, instance.work_directory_id AS directory_id").
		Joins("JOIN work_directories ON work_directories.id = instance.work_directory_id AND work_directories.deleted_at IS NULL").
		Order("instance.id").Find(&instances).Error
	if err != nil {
		return result, err
	}
	associated := make(map[uint][]workDirectoryInstance)
	for _, inst := range instances {
		associated[inst.DirectoryID] = append(associated[inst.DirectoryID], inst)
	}
	for i := range result.Directories {
		dir := &result.Directories[i]
		dir.Instances = associated[dir.ID]
		if value(dir.OwnerID) == userID && dir.RuntimeID != nil && dir.IdleSince != nil && len(dir.Instances) == 0 {
			_, check := reusableDirectory(ctx, dir.ID, userID, dir.NodeID, false)
			dir.Reusable = check == nil
		}
		if dir.DiskBytes == nil {
			result.Unmeasured++
		} else {
			result.DiskBytes += *dir.DiskBytes
		}
	}
	return result, nil
}

func AssignWorkDirectory(ctx context.Context, id, ownerID uint) error {
	workDirectoryMu.Lock()
	defer workDirectoryMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	var owner WorkDirectoryMember
	if err := workDirectoryMembers(db).Select("id").First(&owner, ownerID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrWorkDirectoryOwner
		}
		return err
	}
	var dir instanceModel.WorkDirectory
	if err := db.First(&dir, id).Error; err != nil {
		return err
	}
	if dir.RuntimeID != nil && value(dir.OwnerID) != ownerID {
		return ErrWorkDirectoryOwner
	}
	updated := db.Model(&instanceModel.WorkDirectory{}).Where("id = ?", id).
		Updates(map[string]any{"owner_id": ownerID, "owner_assigned": true})
	if updated.Error == nil && updated.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return updated.Error
}

func DeleteWorkDirectory(ctx context.Context, id uint, name string, ownerID *uint) error {
	workDirectoryMu.Lock()
	defer workDirectoryMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	var dir instanceModel.WorkDirectory
	if err := db.First(&dir, id).Error; err != nil {
		return err
	}
	if name != dir.Name || value(ownerID) != value(dir.OwnerID) {
		return ErrWorkDirectoryChanged
	}
	var count int64
	if err := db.Model(&instanceModel.Instance{}).Where("work_directory_id = ?", id).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 || dir.IdleSince == nil {
		return ErrWorkDirectoryInUse
	}
	if err := db.Model(&instanceModel.WorkDirectoryCopy{}).Where("source_id = ? AND status IN ?", id, activeCopyStates).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrWorkDirectoryCopying
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := removeWorkDirectory(dir.Path); err != nil {
		return errors.Join(ErrWorkDirectoryUnavailable, err)
	}
	// Record the result even if the client stopped waiting while files were being removed.
	return global.GVA_DB.WithContext(context.WithoutCancel(ctx)).Delete(&dir).Error
}
