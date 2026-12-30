package instance

import (
	"context"
	"errors"
	"fmt"
	registry "github.com/flipped-aurora/gin-vue-admin/server/service/imageregistry"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	instanceReq "github.com/flipped-aurora/gin-vue-admin/server/model/instance/request"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	portService "github.com/flipped-aurora/gin-vue-admin/server/plugin/portforward/service"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

type DatasetBinding struct {
	Reference string `json:"reference"`
	Target    string `json:"target"`
	Version   string `json:"version"`
}

// InstanceWithUser 包含用户信息的实例结构体
type InstanceWithUser struct {
	DatasetBindings    []DatasetBinding `json:"datasetBindings" gorm:"-"`
	ActualGPUDeviceIDs []string         `json:"actualGpuDeviceIds,omitempty" gorm:"-"`
	RecoveryReason     string           `json:"recoveryReason,omitempty" gorm:"-"`
	instanceModel.Instance
	UserName             string        `json:"userName"` // 创建用户名
	HasSshPassword       bool          `json:"hasSshPassword"`
	CanRevealSshPassword bool          `json:"canRevealSshPassword" gorm:"-"`
	HasWorkspace         bool          `json:"hasWorkspace"`
	ModelVersionIDs      []uint        `json:"modelVersionIds" gorm:"-"`
	HasPrivateModels     bool          `json:"hasPrivateModels" gorm:"-"`
	HasPrivateDatasets   bool          `json:"hasPrivateDatasets" gorm:"-"`
	Spec                 *instanceSpec `json:"spec" gorm:"-"`
}

type InstanceService struct{}

var dockerService = &DockerService{}
var provisionMu sync.Mutex
var ErrDatasetPermission = errors.New("没有权限")

// Check the owner even for non-HTTP callers such as restore jobs.
func selfServiceOwner(db *gorm.DB, owner uint) (bool, error) {
	var account system.SysUser
	if err := db.Select("authority_id").First(&account, owner).Error; err != nil {
		return false, errRuntimeIdentity
	}
	return account.AuthorityId != system.MedAIAdminAuthority, nil
}

func memberCreationReady(ctx context.Context, owner uint, spec instanceSpec) error {
	if spec.CpuCores <= 0 || spec.MemoryGb <= 0 {
		return errors.New("规格必须限制 CPU 和内存")
	}
	cli, err := localDiskClient()
	if err != nil {
		return err
	}
	defer cli.Close()
	if _, err = CheckNetworkIsolation(ctx, cli, ""); err != nil {
		return err
	}
	limits, err := storageLimits(global.GVA_DB.WithContext(ctx))
	if !quotaEnabled() || err != nil || limits.usage("workspace", owner).LimitGiB == 0 {
		return ErrStorageQuota
	}
	return nil
}

// CreateInstance 创建实例管理记录并创建Docker容器
func (instanceService *InstanceService) CreateInstance(ctx context.Context, inst *instanceModel.Instance, password SSHPassword, snapshotID string) error {
	if inst.SshAuthMode == "" {
		inst.SshAuthMode = instanceModel.SSHAuthPassword
	}
	if !instanceModel.ValidSSHAuthMode(inst.SshAuthMode) {
		return ErrSSHAuthMode
	}
	var ownerID uint
	if inst.UserId != nil && *inst.UserId > 0 {
		ownerID = uint(*inst.UserId)
	}
	provisionMu.Lock()
	defer provisionMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)

	// Requests retried after a lost response must not recreate the container
	// or disclose its initial password again.
	if inst.CreationRequestID != "" {
		var count int64
		if err := db.Model(&instanceModel.Instance{}).Where("user_id = ? AND creation_request_id = ?", ownerID, inst.CreationRequestID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("重复创建请求，请刷新实例列表核对结果")
		}
	}

	identity, err := runtimeIdentity(db, ownerID)
	if err != nil {
		return err
	}

	var restore *restoration
	if snapshotID != "" {
		restore, err = openSnapshot(ctx, ownerID, snapshotID, value(inst.ImageId))
		if err != nil {
			return err
		}
		defer restore.layer.Close()
	}
	member, err := selfServiceOwner(db, ownerID)
	if err != nil {
		return err
	}
	if member {
		for _, ref := range inst.MountedDatasets {
			if !strings.HasPrefix(ref, "public:") && !strings.HasPrefix(ref, "private:") {
				return fmt.Errorf("%w：只能挂载公开或本人私有数据集", ErrDatasetPermission)
			}
		}
	}
	if err := reserveIdentity(db, identity); err != nil {
		return err
	}
	if configuredWorkspaceRoot() == "" {
		return errors.New("个人工作目录配置无效，请联系管理员检查 EVAL_WORKSPACE_ROOT")
	}
	// 1. 获取镜像信息
	var image imageregistry.ImageRegistry
	if inst.ImageId == nil {
		return fmt.Errorf("镜像ID不能为空")
	}
	if err := db.First(&image, *inst.ImageId).Error; err != nil {
		return fmt.Errorf("获取镜像信息失败: %v", err)
	}

	// 2. 获取产品规格信息
	spec, err := resolveInstanceSpec(db, *inst)
	if err != nil {
		return err
	}
	inst.ProvisionedSpec = &spec.ResourceSpec
	inst.SpecMode = spec.mode
	if spec.mode == instanceModel.SpecCustom {
		inst.SpecId = nil
		inst.CustomSpecName = spec.Name
		inst.CustomGpuModel = spec.GpuModel
	} else {
		inst.CustomSpec = instanceModel.CustomSpec{}
	}

	// 3. 获取算力节点信息
	var node computenode.ComputeNode
	if inst.NodeId == nil {
		return fmt.Errorf("算力节点ID不能为空")
	}
	if err := db.First(&node, *inst.NodeId).Error; err != nil {
		return fmt.Errorf("获取算力节点信息失败: %v", err)
	}

	if err := registry.CheckImage(image, node.ID); err != nil {
		return err
	}
	restoringPinned := restore != nil && restore.Digest == value(image.Address) && strings.HasPrefix(restore.Digest, "sha256:")
	if (!restoringPinned && !value(image.IsOnShelf)) ||
		!spec.onShelf ||
		node.IsOnShelf == nil || !*node.IsOnShelf {
		return fmt.Errorf("镜像、规格和算力节点必须已上架")
	}
	if value(node.DockerAddress) != localDockerAddress {
		return fmt.Errorf("请选择本地 Docker 节点")
	}
	if (member || spec.mode == instanceModel.SpecCustom) && spec.SupportMemorySplit && !value(image.SupportMemorySplit) {
		return fmt.Errorf("所选镜像不支持显存切分")
	}
	if inst.WorkDirectoryID != nil {
		if _, err := reusableDirectory(ctx, *inst.WorkDirectoryID, ownerID, node.ID, false); err != nil {
			return err
		}
	}
	if restore != nil && spec.SystemDiskGb <= 0 {
		return errors.New("恢复环境需要已启用硬配额的系统盘")
	}
	if err := checkDiskAllowance(db, ownerID, spec.SystemDiskGb); err != nil {
		return err
	}
	if err := checkComputeQuota(ctx, ownerID, 0, spec); err != nil {
		return err
	}
	if spec.GpuCount > 0 && !probeImageID.MatchString(value(image.Address)) {
		return errors.New("基础镜像仅供无卡使用，请选择已验证的训练镜像")
	}
	if member || restore != nil {
		if err := memberCreationReady(ctx, ownerID, spec); err != nil {
			return err
		}
	}
	nodes, err := availableNodes(ctx, spec, inst.SpecId, SchedulingRequestMeta{}, node.ID, ownerID)
	if err != nil {
		return err
	}
	available := false
	for _, candidate := range nodes {
		if candidate.ID == node.ID {
			if err := checkBorrow(ctx, ownerID, node.ID, 0, "create", candidate.BorrowedGPUs, true); err != nil {
				return err
			}
			inst.GPUDeviceIDs = candidate.gpuDeviceIDs
			available = true
			break
		}
	}
	if !available {
		return fmt.Errorf("算力节点资源不足")
	}

	return filemanager.WithDatasetDirectories(ownerID, !member, inst.MountedDatasets, func(mounts []instanceModel.DatasetMount) error {
		inst.DatasetMounts = mounts
		inst.MountedDatasets = nil
		for _, mount := range mounts {
			inst.MountedDatasets = append(inst.MountedDatasets, mount.Reference)
		}
		return provisionInstance(ctx, inst, password, &image, &node, spec, identity, restore)
	})
}

func provisionInstance(ctx context.Context, inst *instanceModel.Instance, password SSHPassword, image *imageregistry.ImageRegistry, node *computenode.ComputeNode, spec instanceSpec, identity instanceModel.RuntimeIdentity, restore *restoration) (err error) {
	// 4. 先创建数据库记录获取ID
	initialStatus := "creating"
	inst.ContainerStatus = &initialStatus
	save := func() error {
		db := global.GVA_DB.WithContext(ctx)
		inst.ModelMounts = nil
		if len(inst.ModelVersionIDs) == 0 {
			return password.createRecord(db, inst)
		}
		// Hold version locks through the creation of the durable reference.
		return db.Transaction(func(tx *gorm.DB) error {
			mounts, err := modellibrary.PrepareMounts(tx, identity.OwnerID, inst.ModelVersionIDs)
			if err != nil {
				return err
			}
			inst.ModelMounts = mounts
			return password.createRecord(tx, inst)
		})
	}
	// Reserve the registered ID before Docker can write. Deletion checks
	// live associations under the same lock, including creating instances.
	var retained instanceModel.WorkDirectory
	if inst.WorkDirectoryID != nil {
		workDirectoryMu.Lock()
		retained, err = reusableDirectory(ctx, *inst.WorkDirectoryID, identity.OwnerID, node.ID, true)
		if err == nil {
			err = save()
		}
		workDirectoryMu.Unlock()
	} else {
		err = save()
	}
	if err != nil {
		return fmt.Errorf("创建实例记录失败: %w", err)
	}

	// 5. 生成容器名称
	instanceName := inst.Name
	if instanceName == nil || *instanceName == "" {
		name := fmt.Sprintf("instance-%d", inst.ID)
		instanceName = &name
	}
	// No Docker call is possible until this unique lookup key is durable.
	containerName := dockerService.GenerateInstanceName(*instanceName, inst.ID) + "-" + uuid.NewString()
	if result := global.GVA_DB.WithContext(ctx).Model(inst).Update("container_name", containerName); result.Error != nil || result.RowsAffected != 1 {
		return errors.Join(errProvisionUnknown, result.Error)
	}

	// 6. 构建容器配置
	containerConfig := dockerService.BuildContainerConfig(image, spec, node, containerName)
	containerConfig.runtimeID = identity.UnixID
	containerConfig.restore = restore
	containerConfig.retainedPath = retained.Path
	containerConfig.DatasetMounts = inst.DatasetMounts
	containerConfig.ModelMounts = inst.ModelMounts
	containerConfig.GPUDeviceIDs = inst.GPUDeviceIDs
	// Record the runtime identity before Docker can run the workload. A crash
	// after start can then be reconciled by directory registration.
	containerConfig.beforeStart = func(id string) error {
		result := global.GVA_DB.WithContext(ctx).Model(inst).Updates(map[string]any{"container_id": id, "container_name": containerName})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("实例记录已变化，无法启动容器")
		}
		return nil
	}

	// 7. 创建Docker容器
	containerID, err := dockerService.CreateContainer(ctx, node, containerConfig)
	if err != nil {
		if len(inst.ModelMounts) != 0 && strings.Contains(err.Error(), filemanager.DatasetRoot()) {
			err = errors.New("模型挂载失败，请核对版本文件和读取权限")
		}
		if containerID == "" && containerConfig.workspacePath != "" {
			// The container is gone, but its entrypoint may have written /data.
			// If registration fails the creating row remains for normal recovery.
			return errors.Join(fmt.Errorf("创建Docker容器失败: %w", err), releaseProvision(global.GVA_DB, inst, containerConfig.workspacePath, identity.UnixID))
		}
		return errors.Join(fmt.Errorf("创建Docker容器失败: %w", err),
			finishFailedProvision(inst, containerID, containerName, containerConfig.workspacePath))
	}

	// Publish running status and the directory association together.
	inst.Name = instanceName
	if err := publishProvision(ctx, inst, identity, retained, containerID, containerName, containerConfig.workspacePath); err != nil {
		// Docker has started. Keep the reservation for reconciliation.
		return errors.Join(errProvisionUnknown, err)
	}
	inst.ContainerName = &containerName
	return nil
}

func publishProvision(ctx context.Context, inst *instanceModel.Instance, identity instanceModel.RuntimeIdentity, retained instanceModel.WorkDirectory, containerID, containerName, workspace string) error {
	workDirectoryMu.Lock()
	defer workDirectoryMu.Unlock()
	return global.GVA_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		update := tx.Model(inst).Where("container_status = ?", "creating").Updates(map[string]any{
			"container_id": containerID, "container_name": containerName, "container_status": "running",
		})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return fmt.Errorf("实例记录已变化，无法登记容器")
		}
		if len(inst.GPUDeviceIDs) > 0 {
			if err := SyncGPUAllocation(tx, *inst, time.Now(), "running"); err != nil {
				return err
			}
		}
		if retained.ID != 0 {
			result := tx.Model(&retained).Where("idle_since IS NOT NULL AND owner_id = ? AND runtime_id = ? AND node_id = ? AND path = ?", identity.OwnerID, identity.UnixID, value(inst.NodeId), retained.Path).Update("idle_since", nil)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrWorkDirectoryChanged
			}
			return nil
		}
		if workspace != "" {
			dir, err := attachWorkDirectory(tx, inst, workspace)
			if err != nil {
				return err
			}
			if value(dir.OwnerID) != identity.OwnerID || dir.RuntimeID != nil {
				return errRuntimeIdentity
			}
			return tx.Model(&dir).Update("runtime_id", identity.UnixID).Error
		}
		return nil
	})
}

func finishFailedProvision(inst *instanceModel.Instance, containerID, containerName, workspacePath string) error {
	if containerID == "" && workspacePath == "" {
		return global.GVA_DB.Delete(inst).Error
	}
	return global.GVA_DB.Model(inst).Updates(map[string]any{
		"container_id": containerID, "container_name": containerName, "container_status": "creating",
	}).Error
}

// DeleteInstance 删除实例管理记录并删除Docker容器
func (instanceService *InstanceService) DeleteInstance(ctx context.Context, ID string, userID uint, isAdmin bool) (err error) {
	provisionMu.Lock()
	defer provisionMu.Unlock()

	db := global.GVA_DB.WithContext(ctx)
	// 1. 获取实例信息
	var inst instanceModel.Instance
	if err = db.Unscoped().Where("id = ?", ID).First(&inst).Error; err != nil {
		return fmt.Errorf("获取实例信息失败: %v", err)
	}

	// 权限检查：普通用户只能删除自己创建的实例
	if !isAdmin {
		userIDInt64 := int64(userID)
		if inst.UserId == nil || *inst.UserId != userIDInt64 {
			return fmt.Errorf("无权删除此实例")
		}
	}
	if inst.DeletedAt.Valid {
		return nil
	}
	if err := checkSwitchSettled(ctx, inst.ID); err != nil {
		return err
	}
	if value(inst.ContainerStatus) == "creating" {
		return errProvisionUnknown
	}
	workDirectoryMu.Lock()
	err = db.First(&inst, inst.ID).Error
	if err == nil {
		_, err = ensureInstanceWorkDirectory(db, &inst)
	}
	workDirectoryMu.Unlock()
	if err != nil && !errors.Is(err, errWorkDirectoryMissing) {
		return err
	}

	// 2. 如果有容器ID，先删除Docker容器
	if inst.ContainerId != nil && *inst.ContainerId != "" && inst.NodeId != nil {
		var node computenode.ComputeNode
		if err := db.Unscoped().Where("id = ?", *inst.NodeId).First(&node).Error; err != nil {
			return err
		}
		containerName := ""
		if inst.ContainerName != nil {
			containerName = *inst.ContainerName
		}
		if err := dockerService.DeleteContainer(ctx, &node, *inst.ContainerId, containerName); err != nil {
			return err
		}
	}
	if err := portService.PortForward.DeleteInstanceForwards(inst.ID); err != nil {
		return err
	}

	workDirectoryMu.Lock()
	defer workDirectoryMu.Unlock()
	directoryID := inst.WorkDirectoryID
	cleanupDB := global.GVA_DB.WithContext(context.WithoutCancel(ctx))
	err = cleanupDB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&inst).UpdateColumns(map[string]any{"work_directory_id": nil, "ssh_password_ciphertext": nil}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&inst).Error; err != nil {
			return err
		}
		if len(inst.GPUDeviceIDs) > 0 {
			if err := SyncGPUAllocation(tx, inst, time.Now(), "released"); err != nil {
				return err
			}
		}
		return detachWorkDirectory(tx, directoryID)
	})
	if err == nil && (inst.HasPrivateDatasets() || inst.HasPrivateModels()) {
		if cleanupErr := releaseUnusedViews(cleanupDB, inst); cleanupErr != nil {
			global.GVA_LOG.Warn("回收闲置资源挂载目录失败", zap.Uint("instance", inst.ID))
		}
	}
	return err
}

// DeleteInstanceByIds 批量删除实例管理记录并删除Docker容器
func (instanceService *InstanceService) DeleteInstanceByIds(ctx context.Context, IDs []string, userID uint, isAdmin bool) (deleted []string, err error) {
	if !isAdmin {
		return nil, errors.New("无权批量删除实例")
	}
	// 逐个删除以确保容器也被删除
	for _, id := range IDs {
		if delErr := instanceService.DeleteInstance(ctx, id, userID, isAdmin); delErr != nil {
			global.GVA_LOG.Warn("删除实例失败", zap.String("id", id), zap.Error(delErr))
			// 如果是权限错误，直接返回
			if delErr.Error() == "无权删除此实例" {
				return deleted, errors.Join(err, delErr)
			}
			err = errors.Join(err, fmt.Errorf("实例 %s: %w", id, delErr))
		} else {
			deleted = append(deleted, id)
		}
	}
	return deleted, err
}

// DeleteUnusedNodes serializes node removal with instance provisioning.
func DeleteUnusedNodes(ctx context.Context, ids []string) error {
	provisionMu.Lock()
	defer provisionMu.Unlock()

	return global.GVA_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&instanceModel.Instance{}).Where("node_id IN ?", ids).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return fmt.Errorf("算力节点仍有关联实例，请先处理这些实例")
		}
		return tx.Delete(&computenode.ComputeNode{}, "id IN ?", ids).Error
	})
}

// UpdateInstance 更新实例管理记录
// Author [yourname](https://github.com/yourname)
func (instanceService *InstanceService) UpdateInstance(ctx context.Context, inst instanceModel.Instance) (err error) {
	// Provisioned custom resources and mount sources describe the actual container.
	inst.SpecMode, inst.CustomSpec = "", instanceModel.CustomSpec{}
	err = global.GVA_DB.WithContext(ctx).Model(&instanceModel.Instance{}).Where("id = ?", inst.ID).
		Omit("SshAuthVersion", "SshAuthMode", "SshPasswordHash", "SshPasswordCiphertext", "MigratedLegacy", "CreationRequestID", "ContainerStatus", "MountedDatasets", "DatasetMounts", "ModelMounts", "UserId", "NodeId", "ContainerId", "ContainerName").Updates(&inst).Error
	return err
}

func (inst *InstanceWithUser) ShowDatasetsTo(userID uint) {
	if value(inst.ContainerStatus) == "running" {
		inst.ActualGPUDeviceIDs = inst.GPUDeviceIDs
	}
	if value(inst.ContainerStatus) == "creating" {
		inst.RecoveryReason = errProvisionUnknown.Error()
	}
	inst.DatasetBindings = make([]DatasetBinding, 0, len(inst.DatasetMounts))
	if len(inst.DatasetMounts) == 0 {
		for i, reference := range inst.MountedDatasets {
			if strings.HasPrefix(reference, "public:") || strings.HasPrefix(reference, "private:") {
				inst.MountedDatasets[i] = "./" + reference
			}
			inst.DatasetBindings = append(inst.DatasetBindings, DatasetBinding{Reference: inst.MountedDatasets[i], Target: "/datasets/" + reference})
		}
	}
	inst.HasPrivateModels = inst.Instance.HasPrivateModels()
	inst.ModelVersionIDs = make([]uint, 0, len(inst.ModelMounts))
	for _, mount := range inst.ModelMounts {
		if mount.Visibility != instanceModel.DatasetPublic && !inst.Instance.CanReadContainer(userID, false) {
			continue
		}
		if id, ok := instanceModel.ModelVersionID(mount.Reference); ok {
			inst.ModelVersionIDs = append(inst.ModelVersionIDs, id)
		}
	}
	inst.HasPrivateDatasets = inst.Instance.HasPrivateDatasets()
	if len(inst.DatasetMounts) != 0 {
		inst.MountedDatasets = nil
		for _, mount := range inst.DatasetMounts {
			if mount.Visibility == instanceModel.DatasetPrivate && !inst.Instance.CanReadContainer(userID, false) {
				continue
			}
			inst.MountedDatasets = append(inst.MountedDatasets, mount.Reference)
			inst.DatasetBindings = append(inst.DatasetBindings, DatasetBinding{Reference: mount.Reference, Target: mount.Target, Version: mount.Version})
		}
	}
}

// GetInstance 根据ID获取实例管理记录
// Author [yourname](https://github.com/yourname)
func (instanceService *InstanceService) GetInstance(ctx context.Context, ID string) (inst InstanceWithUser, err error) {
	var instance instanceModel.Instance
	err = global.GVA_DB.Where("id = ?", ID).First(&instance).Error
	if err != nil {
		return
	}

	inst.Instance = instance
	inst.SshAuthMode = instanceModel.EffectiveSSHAuthMode(instance.SshAuthMode)
	inst.HasSshPassword = instance.SshPasswordHash != ""
	inst.CanRevealSshPassword = len(instance.SshPasswordCiphertext) != 0
	inst.populateSpec(global.GVA_DB.WithContext(ctx))
	// 查询用户信息
	if instance.UserId != nil {
		var username string
		global.GVA_DB.Table("sys_users").Where("id = ?", *instance.UserId).Select("username").Scan(&username)
		inst.UserName = username
	}
	return
}

// GetInstanceInfoList 分页获取实例管理记录
// Author [yourname](https://github.com/yourname)
func (instanceService *InstanceService) GetInstanceInfoList(ctx context.Context, info instanceReq.InstanceSearch, userID uint, isAdmin bool) (list []InstanceWithUser, total int64, err error) {
	limit := info.PageSize
	offset := info.PageSize * (info.Page - 1)
	// 创建db，使用 Left Join 关联用户表
	db := global.GVA_DB.Table("instance").
		Select("instance.*, sys_users.username as user_name").
		Joins("LEFT JOIN sys_users ON instance.user_id = sys_users.id").
		Where("instance.deleted_at IS NULL")
	var instances []InstanceWithUser
	// 如果有条件搜索 下方会自动创建搜索语句
	if len(info.CreatedAtRange) == 2 {
		db = db.Where("instance.created_at BETWEEN ? AND ?", info.CreatedAtRange[0], info.CreatedAtRange[1])
	}

	// 权限控制：普通用户只能看到自己创建的实例
	if !isAdmin {
		userIDInt64 := int64(userID)
		db = db.Where("instance.user_id = ?", userIDInt64)
	}

	if info.ImageId != nil {
		db = db.Where("instance.image_id = ?", *info.ImageId)
	}
	if info.SpecId != nil {
		db = db.Where("instance.spec_id = ?", *info.SpecId)
	}
	if info.UserId != nil {
		db = db.Where("instance.user_id = ?", *info.UserId)
	}
	if info.NodeId != nil {
		db = db.Where("instance.node_id = ?", *info.NodeId)
	}
	if info.ContainerId != nil && *info.ContainerId != "" {
		db = db.Where("instance.container_id LIKE ?", "%"+*info.ContainerId+"%")
	}
	if info.Name != nil && *info.Name != "" {
		db = db.Where("instance.name LIKE ?", "%"+*info.Name+"%")
	}
	if info.ContainerStatus != nil && *info.ContainerStatus != "" {
		db = db.Where("instance.container_status = ?", *info.ContainerStatus)
	}

	// 使用单独的查询来统计总数，避免 JOIN 影响计数
	countDB := global.GVA_DB.Model(&instanceModel.Instance{})
	// 应用相同的过滤条件
	if len(info.CreatedAtRange) == 2 {
		countDB = countDB.Where("created_at BETWEEN ? AND ?", info.CreatedAtRange[0], info.CreatedAtRange[1])
	}
	if !isAdmin {
		userIDInt64 := int64(userID)
		countDB = countDB.Where("user_id = ?", userIDInt64)
	}
	if info.ImageId != nil {
		countDB = countDB.Where("image_id = ?", *info.ImageId)
	}
	if info.SpecId != nil {
		countDB = countDB.Where("spec_id = ?", *info.SpecId)
	}
	if info.UserId != nil {
		countDB = countDB.Where("user_id = ?", *info.UserId)
	}
	if info.NodeId != nil {
		countDB = countDB.Where("node_id = ?", *info.NodeId)
	}
	if info.ContainerId != nil && *info.ContainerId != "" {
		countDB = countDB.Where("container_id LIKE ?", "%"+*info.ContainerId+"%")
	}
	if info.Name != nil && *info.Name != "" {
		countDB = countDB.Where("name LIKE ?", "%"+*info.Name+"%")
	}
	if info.ContainerStatus != nil && *info.ContainerStatus != "" {
		countDB = countDB.Where("container_status = ?", *info.ContainerStatus)
	}
	err = countDB.Count(&total).Error
	if err != nil {
		return
	}

	if limit != 0 {
		db = db.Limit(limit).Offset(offset)
	}

	err = db.Find(&instances).Error
	for i := range instances {
		instances[i].SshAuthMode = instanceModel.EffectiveSSHAuthMode(instances[i].SshAuthMode)
		instances[i].HasSshPassword = instances[i].SshPasswordHash != ""
		instances[i].CanRevealSshPassword = len(instances[i].SshPasswordCiphertext) != 0
		instances[i].populateSpec(global.GVA_DB.WithContext(ctx))
	}
	populateWorkspaces(instances, userID, isAdmin)
	return instances, total, err
}
func (instanceService *InstanceService) GetInstanceDataSource(ctx context.Context, owner uint, admin bool) (res map[string][]map[string]any, err error) {
	res = make(map[string][]map[string]any)

	// 只返回已上架的镜像
	imageId, err := registry.ImageOptions(ctx)
	if err != nil {
		return nil, err
	}
	res["imageId"] = imageId

	// 节点列表（初始为空，需要根据产品规格动态获取）
	nodeId := make([]map[string]any, 0)
	res["nodeId"] = nodeId

	// 所有节点列表（用于搜索过滤）
	allNodes := make([]map[string]any, 0)
	nodes := global.GVA_DB.WithContext(ctx).Model(&computenode.ComputeNode{})
	if !admin {
		nodes = nodes.Where("is_on_shelf = ? AND docker_address = ?", true, localDockerAddress)
	}
	if err := nodes.Select("name as label,id as value").Scan(&allNodes).Error; err != nil {
		return nil, err
	}
	res["allNodes"] = allNodes

	gpuNodes := make([]map[string]any, 0)
	if err := global.GVA_DB.WithContext(ctx).Model(&computenode.ComputeNode{}).
		Where("is_on_shelf = ? AND docker_address = ? AND gpu_count > 0", true, localDockerAddress).
		Select("id, gpu_name AS model, memory_capacity AS memoryCapacity, gpu_count AS count").
		Scan(&gpuNodes).Error; err != nil {
		return nil, err
	}
	res["gpuNodes"] = gpuNodes

	limits, err := diskLimits(global.GVA_DB.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	limit, configured := limits[owner]
	if !configured {
		limit, configured = limits[0]
	}
	quota := map[string]any{"supported": true, "configured": configured, "limitGiB": limit}
	if configured {
		remaining, usageErr := remainingSystemDisk(global.GVA_DB.WithContext(ctx), owner, limit)
		quota["remainingGiB"] = remaining
		if usageErr != nil {
			quota["accountReason"] = usageErr.Error()
		}
	}
	if probeErr := SystemDiskReady(ctx); probeErr != nil {
		quota["supported"] = false
		quota["reason"] = probeErr.Error()
	}
	res["systemDiskQuota"] = []map[string]any{quota}

	// 只返回已上架的产品规格，并包含详细信息用于前端显示
	specId := make([]map[string]any, 0)
	global.GVA_DB.Table("product_spec").Where("deleted_at IS NULL AND is_on_shelf = ?", true).
		Select("id as value, name, gpu_model, gpu_count, memory_capacity, cpu_cores, memory_gb, system_disk_gb, data_disk_gb, support_memory_split as supportMemorySplit").
		Scan(&specId)
	// 为每个规格生成显示标签
	for i := range specId {
		item := specId[i]
		name := item["name"]
		gpuModel := item["gpu_model"]
		gpuCount := item["gpu_count"]
		cpuCores := item["cpu_cores"]
		memoryGb := item["memory_gb"]
		systemDiskGb := item["system_disk_gb"]
		dataDiskGb := item["data_disk_gb"]
		// 格式: 名称 | GPU型号 x 数量 | CPU核心 | 内存GB | 系统盘GB | 数据盘GB
		label := formatSpecLabel(name, gpuModel, gpuCount, cpuCores, memoryGb, systemDiskGb, dataDiskGb)
		specId[i]["label"] = label
	}
	res["specId"] = specId

	if admin {
		userId := make([]map[string]any, 0)
		global.GVA_DB.Table("sys_users").Where("deleted_at IS NULL").Select("username as label,id as value").Scan(&userId)
		res["userId"] = userId
	}
	return
}

// formatSpecLabel 格式化产品规格标签
func formatSpecLabel(name, gpuModel, gpuCount, cpuCores, memoryGb, systemDiskGb, dataDiskGb any) string {
	label := ""
	if name != nil {
		label = name.(string)
	}
	if gpuModel != nil {
		label += " | " + gpuModel.(string)
		if gpuCount != nil {
			count := int64(0)
			switch v := gpuCount.(type) {
			case int64:
				count = v
			case int:
				count = int64(v)
			case float64:
				count = int64(v)
			}
			if count > 0 {
				label += " x " + strconv.FormatInt(count, 10)
			}
		}
	}
	if cpuCores != nil {
		cores := int64(0)
		switch v := cpuCores.(type) {
		case int64:
			cores = v
		case int:
			cores = int64(v)
		case float64:
			cores = int64(v)
		}
		if cores > 0 {
			label += " | " + strconv.FormatInt(cores, 10) + "核"
		}
	}
	if memoryGb != nil {
		mem := int64(0)
		switch v := memoryGb.(type) {
		case int64:
			mem = v
		case int:
			mem = int64(v)
		case float64:
			mem = int64(v)
		}
		if mem > 0 {
			label += " | " + strconv.FormatInt(mem, 10) + "G内存"
		}
	}
	// 系统盘
	if systemDiskGb != nil {
		disk := int64(0)
		switch v := systemDiskGb.(type) {
		case int64:
			disk = v
		case int:
			disk = int64(v)
		case float64:
			disk = int64(v)
		}
		if disk > 0 {
			label += " | 系统盘" + strconv.FormatInt(disk, 10) + "G"
		}
	}
	// 数据盘
	if dataDiskGb != nil {
		disk := int64(0)
		switch v := dataDiskGb.(type) {
		case int64:
			disk = v
		case int:
			disk = int64(v)
		case float64:
			disk = int64(v)
		}
		if disk > 0 {
			label += " | 数据盘" + strconv.FormatInt(disk, 10) + "G"
		}
	}
	return label
}
func (instanceService *InstanceService) GetInstancePublic(ctx context.Context) {
	// 此方法为获取数据源定义的数据
	// 请自行实现
}

// AvailableNode 可用节点信息
type AvailableNode struct {
	BorrowPreview
	ID                  uint   `json:"id"`
	Name                string `json:"name"`
	Region              string `json:"region"`
	GpuName             string `json:"gpuName"`
	GpuCount            int64  `json:"gpuCount"`     // 节点总GPU数量
	AvailableGpu        int64  `json:"availableGpu"` // 可用GPU数量
	Cpu                 string `json:"cpu"`
	AvailableCpu        int64  `json:"availableCpu"` // 可用CPU核心数
	Memory              string `json:"memory"`
	AvailableMemory     int64  `json:"availableMemory"` // 可用内存(GB)
	MemoryCapacity      int64  `json:"memoryCapacity"`  // 显存容量(GB)
	SystemDisk          string `json:"systemDisk"`
	AvailableSystemDisk int64  `json:"availableSystemDisk"` // 可用系统盘(GB)
	DataDisk            string `json:"dataDisk"`
	AvailableDataDisk   int64  `json:"availableDataDisk"` // 可用数据盘(GB)
	PublicIp            string `json:"publicIp"`
	gpuDeviceIDs        []string
}

// StartContainer 启动容器
func (s *InstanceService) StartContainer(ctx context.Context, ID string, admin bool) error {
	return s.changeContainerState(ctx, ID, "start", admin)
}

func (s *InstanceService) StopContainer(ctx context.Context, ID string) error {
	return s.changeContainerState(ctx, ID, "stop", false)
}

func (s *InstanceService) RestartContainer(ctx context.Context, ID string, admin bool) error {
	return s.changeContainerState(ctx, ID, "restart", admin)
}

// GetContainerLogs 获取容器日志
func (instanceService *InstanceService) GetContainerLogs(ctx context.Context, inst *instanceModel.Instance, tail string) (string, error) {
	node, err := containerNode(ctx, inst)
	if err != nil {
		return "", err
	}
	if inst.ContainerId == nil || *inst.ContainerId == "" {
		return "", fmt.Errorf("容器ID为空")
	}

	return dockerService.GetContainerLogs(ctx, node, *inst.ContainerId, tail)
}

func containerNode(ctx context.Context, inst *instanceModel.Instance) (*computenode.ComputeNode, error) {
	var node computenode.ComputeNode
	if value(inst.NodeId) <= 0 || global.GVA_DB.WithContext(ctx).First(&node, *inst.NodeId).Error != nil {
		return nil, errors.New("实例节点不可用")
	}
	return &node, nil
}

// getInstanceAndNode 获取实例和节点信息
func (instanceService *InstanceService) getInstanceAndNode(ID string) (*instanceModel.Instance, *computenode.ComputeNode, error) {
	var inst instanceModel.Instance
	if err := global.GVA_DB.Where("id = ?", ID).First(&inst).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, fmt.Errorf("实例不存在或已被删除")
		}
		return nil, nil, fmt.Errorf("获取实例信息失败: %v", err)
	}

	if inst.NodeId == nil {
		return nil, nil, fmt.Errorf("实例未关联节点")
	}

	var node computenode.ComputeNode
	if err := global.GVA_DB.Unscoped().Where("id = ?", *inst.NodeId).First(&node).Error; err != nil {
		return nil, nil, fmt.Errorf("获取节点信息失败: %v", err)
	}

	return &inst, &node, nil
}
