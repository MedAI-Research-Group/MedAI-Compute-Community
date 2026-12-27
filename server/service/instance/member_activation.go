package instance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
)

var errMemberMounts = errors.New("无法核实实例挂载，请联系管理员核对工作目录、数据集和模型")

// Keep the dataset paths pinned until Docker has opened them. A new member
// grant alone does not make a legacy container safe to run.
func withVerifiedActivation(ctx context.Context, inst *model.Instance, node *computenode.ComputeNode, unmeteredAdmin bool, activate func() error) error {
	if !unmeteredAdmin && (inst.ProvisionedSpec == nil || inst.ProvisionedSpec.SystemDiskGb <= 0) {
		return errors.New("系统盘硬限制未核实，请联系管理员迁移实例")
	}
	if unmeteredAdmin && inst.ProvisionedSpec != nil && inst.ProvisionedSpec.SystemDiskGb > 0 {
		if err := RequireSystemDiskWrite(ctx, *inst); err != nil {
			return err
		}
	}
	owner := uint(value(inst.UserId))
	db := global.GVA_DB.WithContext(ctx)
	var dir model.WorkDirectory
	if owner == 0 || value(inst.WorkDirectoryID) == 0 || db.First(&dir, *inst.WorkDirectoryID).Error != nil ||
		dir.NodeID != node.ID || dir.IdleSince != nil || dir.RuntimeID == nil || value(dir.OwnerID) != owner {
		return errors.New("工作目录运行身份未核实，请联系管理员迁移实例")
	}
	scope, err := openAuthorizedWorkDirectory(dir, owner, false)
	if err != nil {
		return errRuntimeIdentity
	}
	defer scope.Close()
	if !unmeteredAdmin {
		if err := RequireSystemDiskWrite(ctx, *inst); err != nil {
			return err
		}
	}
	cli, err := dockerService.CreateDockerClient(node)
	if err != nil {
		return errors.New("无法核对容器，请联系管理员检查节点")
	}
	defer cli.Close()
	cid := value(inst.ContainerId)
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if !unmeteredAdmin || NetworkIsolationEnabled() {
		if _, err := CheckNetworkIsolation(check, cli, cid); err != nil {
			return err
		}
	}
	c, err := cli.Inspect(check, cid)
	if err != nil || c.ID != cid || c.Config == nil || c.HostConfig == nil ||
		c.Config.User != fmt.Sprintf("%d:%d", *dir.RuntimeID, *dir.RuntimeID) {
		return errRuntimeIdentity
	}
	resources := slices.Concat(inst.DatasetMounts, inst.ModelMounts)
	if !slices.Equal(c.HostConfig.GroupAdd, resourceReaderGroups(resources)) {
		return errRuntimeIdentity
	}
	if err := verifyModelBindings(db, owner, inst.ModelMounts); err != nil {
		return err
	}
	resolved := false
	err = filemanager.WithStoredDatasetDirectories(owner, inst.MigratedLegacy || unmeteredAdmin, inst.MountedDatasets, inst.DatasetMounts, func(mounts []model.DatasetMount) error {
		resolved = true
		for i, mount := range mounts {
			if i >= len(inst.DatasetMounts) || mount != inst.DatasetMounts[i] {
				return fmt.Errorf("%w，请修复第 %d 个数据集绑定", errMemberMounts, i+1)
			}
		}
		if len(mounts) != len(inst.DatasetMounts) {
			return fmt.Errorf("%w，请修复缺失的第 %d 个数据集绑定", errMemberMounts, len(mounts)+1)
		}
		if err := verifyContainerMounts(c.Mounts, dir.Path, resources); err != nil {
			return err
		}

		return activate()
	})
	if !resolved {
		// The resolver reports only selection errors and container targets.
		return fmt.Errorf("%w：%w", errMemberMounts, err)
	}
	return err
}
