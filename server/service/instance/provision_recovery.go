package instance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/containerd/errdefs"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/moby/moby/client"
	"gorm.io/gorm"
)

var errProvisionUnknown = errors.New("创建状态待核实，已保留资源和目录，请稍后重试或联系管理员核对容器身份")

// Startup and periodic registration share the creation lock. A single
// unreachable container must not block recovery of the other reservations.
func recoverDirectoryReservations(ctx context.Context) error {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	var pending []model.Instance
	if err := global.GVA_DB.WithContext(ctx).Where("container_status = ?", "creating").Find(&pending).Error; err != nil {
		return err
	}
	var failures []error
	for i := range pending {
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := recoverProvision(check, &pending[i])
		cancel()
		if err != nil {
			failures = append(failures, fmt.Errorf("实例 %d: %w", pending[i].ID, err))
		}
	}
	return errors.Join(failures...)
}

func recoverProvision(ctx context.Context, inst *model.Instance) error {
	db := global.GVA_DB.WithContext(ctx)
	name, id := value(inst.ContainerName), value(inst.ContainerId)
	// Even older versions required a durable ID and name before Start.
	if name == "" && id == "" {
		return releaseProvision(db, inst, "", 0)
	}
	var node computenode.ComputeNode
	if value(inst.NodeId) <= 0 || db.First(&node, *inst.NodeId).Error != nil || !usesWorkspaceStorage(&node, name) {
		return errProvisionUnknown
	}
	identity, err := runtimeIdentity(db, uint(value(inst.UserId)))
	var stored model.RuntimeIdentity
	if err != nil || db.First(&stored, identity.OwnerID).Error != nil || stored != identity {
		return errRuntimeIdentity
	}
	path := workspaceDataPath(&node, name)
	var retained model.WorkDirectory
	if inst.WorkDirectoryID != nil {
		if db.First(&retained, *inst.WorkDirectoryID).Error != nil || retained.IdleSince == nil || retained.NodeID != node.ID || value(retained.OwnerID) != identity.OwnerID || value(retained.RuntimeID) != identity.UnixID {
			return ErrWorkDirectoryChanged
		}
		path = retained.Path
	}
	if path == "" {
		return ErrWorkDirectoryUnavailable
	}
	cli, err := localDiskClient()
	if err != nil {
		return errProvisionUnknown
	}
	defer cli.Close()
	// The label survives Docker rename. Never treat a failed name lookup,
	// short ID, or name reused by an unrelated container as proof of absence.
	listed, err := cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", "instance="+name)})
	matches := listed.Items
	if err != nil || len(matches) > 1 {
		return errProvisionUnknown
	}
	lookup := id
	if lookup == "" {
		lookup = name
	}
	details, err := cli.Inspect(ctx, lookup)
	if errdefs.IsNotFound(err) && len(matches) == 0 {
		if id != "" {
			if _, e := cli.Inspect(ctx, name); !errdefs.IsNotFound(e) {
				return errProvisionUnknown
			}
		}
		return releaseProvision(db, inst, path, identity.UnixID)
	}
	if err != nil || details.State == nil || details.Config == nil || len(matches) != 1 ||
		len(details.ID) != 64 || matches[0].ID != details.ID || (id != "" && id != details.ID) || details.Name != "/"+name ||
		details.Config.Labels["managed-by"] != "medai-tianqi" || details.Config.Labels["instance"] != name ||
		details.Config.User != fmt.Sprintf("%d:%d", identity.UnixID, identity.UnixID) {
		return errProvisionUnknown
	}
	mounted := false
	for _, m := range details.Mounts {
		if m.Destination == "/data" {
			if mounted || m.Type != "bind" || m.Source != path || !m.RW {
				return errProvisionUnknown
			}
			mounted = true
		}
	}
	if !mounted {
		return errProvisionUnknown
	}
	state := details.State
	if state.Running && state.Status == "running" && !state.Restarting && !state.Paused {
		if len(inst.ModelMounts) > 0 {
			if err := verifyModelBindings(db, identity.OwnerID, inst.ModelMounts); err != nil {
				return err
			}
			if err := verifyContainerMounts(details.Mounts, path, slices.Concat(inst.DatasetMounts, inst.ModelMounts)); err != nil {
				return err
			}
		}
		scope, err := openWorkDirectory(path)
		if err != nil {
			return ErrWorkDirectoryUnavailable
		}
		defer scope.Close()
		if scope.BindOwner(identity.UnixID) != nil {
			return errRuntimeIdentity
		}
		return publishProvision(ctx, inst, identity, retained, details.ID, name, path)
	}
	if state.Running || state.Restarting || state.Paused || (state.Status != "created" && state.Status != "exited") {
		return errProvisionUnknown
	}
	// Non-forced removal fails closed if Docker started the task after inspect.
	if err := cli.Remove(ctx, details.ID, client.ContainerRemoveOptions{}); err != nil && !errdefs.IsNotFound(err) {
		return errProvisionUnknown
	}
	return releaseProvision(db, inst, path, identity.UnixID)
}

// Never discard files after an interruption. A newly allocated workspace
// becomes idle, and a reused workspace keeps its original idle timestamp.
func releaseProvision(db *gorm.DB, inst *model.Instance, path string, uid int) error {
	workDirectoryMu.Lock()
	defer workDirectoryMu.Unlock()
	return db.Transaction(func(tx *gorm.DB) error {
		if inst.WorkDirectoryID == nil && path != "" {
			scope, err := openWorkDirectory(path)
			if err == nil {
				defer scope.Close()
				if scope.BindOwner(uid) != nil {
					return errRuntimeIdentity
				}
				now := time.Now()
				owner := uint(*inst.UserId)
				dir := model.WorkDirectory{Name: value(inst.Name), OwnerID: &owner, NodeID: uint(*inst.NodeId), RuntimeID: &uid, IdleSince: &now, Path: path}
				if err := tx.Create(&dir).Error; err != nil {
					return err
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return ErrWorkDirectoryUnavailable
			}
		}
		return tx.Where("container_status = ?", "creating").Delete(inst).Error
	})
}
