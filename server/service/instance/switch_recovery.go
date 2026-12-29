package instance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/containerd/errdefs"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"gorm.io/gorm"
)

type switchEngine interface {
	Inspect(context.Context, string) (container.InspectResponse, error)
	Stop(context.Context, string, client.ContainerStopOptions) error
	Remove(context.Context, string, client.ContainerRemoveOptions) error
}

func switchRow(db *gorm.DB, j model.SwitchHandoff) *gorm.DB {
	return db.Model(&model.SwitchHandoff{}).Where("instance_id = ? AND candidate_name = ? AND candidate_id = ? AND source_id = ? AND start_requested = ? AND node_id = ? AND user_id = ? AND work_directory_id = ?", j.InstanceID, j.CandidateName, j.CandidateID, j.SourceID, j.StartRequested, j.NodeID, j.UserID, j.WorkDirectoryID)
}

func sourceRow(db *gorm.DB, j model.SwitchHandoff) *gorm.DB {
	return db.Model(&model.Instance{}).Where("id = ? AND container_id = ? AND node_id = ? AND user_id = ? AND work_directory_id = ?", j.InstanceID, j.SourceID, j.NodeID, j.UserID, j.WorkDirectoryID)
}

func advanceSwitch(ctx context.Context, j *model.SwitchHandoff, id string, start bool) error {
	if id == "" || id == j.SourceID || j.StartRequested || start != (j.CandidateID != "") || start && id != j.CandidateID {
		return errSwitchChanged
	}
	db := global.GVA_DB.WithContext(ctx)
	r := switchRow(db, *j).Where("EXISTS (?)", sourceRow(db, *j).Select("1")).Updates(map[string]any{"candidate_id": id, "start_requested": start})
	if r.Error != nil || r.RowsAffected != 1 {
		return errSwitchRecovery
	}
	j.CandidateID, j.StartRequested = id, start
	return nil
}

func clearSwitch(db *gorm.DB, j model.SwitchHandoff) error {
	r := switchRow(db, j).Delete(&model.SwitchHandoff{})
	if r.Error != nil || r.RowsAffected != 1 {
		return errSwitchRecovery
	}
	return nil
}

// A crash exposes either the original binding plus journal, or the verified
// running binding without a journal. Never replay a completed handoff.
func commitSwitch(ctx context.Context, j model.SwitchHandoff, next *model.Instance, demand *demandReview) error {
	if !j.StartRequested || j.CandidateID == "" || j.CandidateID != value(next.ContainerId) || j.InstanceID != next.ID || j.NodeID != value(next.NodeId) || j.UserID != value(next.UserId) || j.WorkDirectoryID != value(next.WorkDirectoryID) {
		return errSwitchChanged
	}
	plan, err := queueShutdown(ctx, *next)
	if err != nil {
		return err
	}
	return global.GVA_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := clearSwitch(tx, j); err != nil {
			return err
		}
		if err := publishSwitchTx(tx, j.SourceID, next); err != nil {
			return err
		}
		if plan != nil {
			if err := saveShutdown(tx, *plan); err != nil {
				return err
			}
		}
		if demand != nil {
			if demand.host != nil {
				return publishHostReturn(tx, *demand.host, next)
			}
			if demand.request.IdleClaim == nil || demand.source.ID != next.ID || len(next.GPUDeviceIDs) != 0 {
				return errSwitchChanged
			}
			return demand.publish(tx)
		}
		if len(next.GPUDeviceIDs) > 0 {
			return SyncGPUAllocation(tx, *next, time.Now(), "running")
		}
		return nil
	})
}

// RecoverSwitches shares the lock used by admission and normal reconciliation.
// Startup recovery never starts a container or tries to infer a healthy commit.
func RecoverSwitches(ctx context.Context) error {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	var pending []model.SwitchHandoff
	if err := global.GVA_DB.WithContext(ctx).Find(&pending).Error; err != nil {
		return err
	}
	var failures []error
	for _, j := range pending {
		if ctx.Err() != nil {
			return errors.Join(ctx.Err(), errors.Join(failures...))
		}
		check, cancel := context.WithTimeout(ctx, 45*time.Second)
		err := recoverPendingSwitch(check, j)
		cancel()
		if err != nil {
			failures = append(failures, fmt.Errorf("instance %d: %w", j.InstanceID, err))
		}
	}
	return errors.Join(failures...)
}

func recoverPendingSwitch(ctx context.Context, j model.SwitchHandoff) error {
	node, err := containerNode(ctx, &model.Instance{NodeId: &j.NodeID})
	if err != nil || value(node.DockerAddress) != localDockerAddress {
		return errSwitchRecovery
	}
	cli, err := dockerService.CreateDockerClient(node)
	if err != nil {
		return err
	}
	defer cli.Close()
	return recoverSwitch(ctx, cli, j)
}

func switchStopped(c container.InspectResponse, id string) bool {
	return c.ID == id && c.State != nil && !c.State.Running && !c.State.Restarting && computeReleased(string(c.State.Status)) && c.HostConfig != nil && c.HostConfig.RestartPolicy.IsNone()
}

func recoverSwitch(ctx context.Context, cli switchEngine, j model.SwitchHandoff) error {
	db := global.GVA_DB.WithContext(ctx)
	var count int64
	if j.InstanceID == 0 || j.SourceID == "" || j.CandidateName == "" || j.SourceID == j.CandidateID || j.StartRequested && j.CandidateID == "" ||
		switchRow(db, j).Count(&count).Error != nil || count != 1 || sourceRow(db, j).Count(&count).Error != nil || count != 1 {
		return errSwitchRecovery
	}
	key := j.CandidateID
	if key == "" {
		key = j.CandidateName
	}
	c, err := cli.Inspect(ctx, key)
	if errdefs.IsNotFound(err) && !j.StartRequested {
		return clearSwitch(db, j)
	}
	if err != nil || c.ID == "" || c.ID == j.SourceID || j.CandidateID != "" && j.CandidateID != c.ID || c.Name != "/"+j.CandidateName || c.Config == nil || c.Config.Labels["medai.switch.previous"] != j.SourceID || c.State == nil {
		return errSwitchRecovery
	}
	if db.Model(&model.Instance{}).Where("container_id = ?", c.ID).Count(&count).Error != nil || count != 0 {
		return errSwitchRecovery
	}
	// Only a never-started copy is disposable. Even a failed start RPC may
	// still complete on the daemon, so leave its journal blocking activation.
	if j.StartRequested || c.State.Status != "created" || !switchStopped(c, c.ID) || c.State.StartedAt != "" && c.State.StartedAt != "0001-01-01T00:00:00Z" {
		if !switchStopped(c, c.ID) {
			if cli.Stop(ctx, c.ID, client.ContainerStopOptions{}) != nil {
				return errSwitchRecovery
			}
			after, e := cli.Inspect(ctx, c.ID)
			if e != nil || !switchStopped(after, c.ID) {
				return errSwitchRecovery
			}
		}
		return errSwitchRecovery
	}
	source, e := cli.Inspect(ctx, j.SourceID)
	if e != nil || source.ID != j.SourceID || source.State == nil {
		return errSwitchRecovery
	}
	if err = cli.Remove(ctx, c.ID, client.ContainerRemoveOptions{}); err != nil && !errdefs.IsNotFound(err) {
		return errSwitchRecovery
	}
	return clearSwitch(db, j)
}

func rollbackSwitch(cli switchEngine, j model.SwitchHandoff, inst *model.Instance, node *computenode.ComputeNode, stopped bool, cause error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if recoverSwitch(ctx, cli, j) != nil {
		return errSwitchRecovery
	}
	if !stopped {
		return cause
	}
	// Re-admit the original allocation only after a provably unused candidate
	// is gone. A released GPU may have been taken by another workload.
	prior := instanceSpec{ResourceSpec: *inst.ProvisionedSpec, mode: inst.SpecMode}
	original, e := switchAdmission(ctx, inst, node, prior)
	if e != nil || !slices.Equal(original, inst.GPUDeviceIDs) || checkSwitchUser(ctx, uint(value(inst.UserId)), 0) != nil ||
		sourceRow(global.GVA_DB.WithContext(ctx), j).Update("container_status", "starting").RowsAffected != 1 ||
		finishContainerState(ctx, inst, node, "start", "running") != nil {
		return fmt.Errorf("%w；原环境已保留，请刷新后重新开机", cause)
	}
	return fmt.Errorf("%w；已重新启动原环境，请重连", cause)
}
