package instance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
)

var errMemberMounts = errors.New("无法核实实例挂载，请联系管理员核对工作目录和数据集")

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
	c, err := cli.ContainerInspect(check, cid)
	if err != nil || c.ContainerJSONBase == nil || c.ID != cid || c.Config == nil || c.HostConfig == nil ||
		c.Config.User != fmt.Sprintf("%d:%d", *dir.RuntimeID, *dir.RuntimeID) {
		return errRuntimeIdentity
	}
	var groups []string
	if len(inst.DatasetMounts) > 0 {
		groups = []string{strconv.Itoa(datasetReaderGID)}
	}
	if !slices.Equal(c.HostConfig.GroupAdd, groups) {
		return errRuntimeIdentity
	}
	verified := false
	err = filemanager.WithDatasetDirectories(owner, inst.MigratedLegacy || unmeteredAdmin, inst.MountedDatasets, func(mounts []model.DatasetMount) error {
		if !slices.Equal(mounts, inst.DatasetMounts) {
			return errMemberMounts
		}
		expected := map[string]string{"/data": dir.Path}
		for _, m := range mounts {
			expected[m.Target] = m.Source
		}
		for _, m := range c.Mounts {
			source, ok := expected[m.Destination]
			if !ok || m.Type != "bind" || m.Source != source || m.RW != (m.Destination == "/data") {
				return errMemberMounts
			}
			delete(expected, m.Destination)
		}
		if len(expected) != 0 {
			return errMemberMounts
		}
		verified = true
		return activate()
	})
	if !verified {
		return errMemberMounts
	}
	return err
}
