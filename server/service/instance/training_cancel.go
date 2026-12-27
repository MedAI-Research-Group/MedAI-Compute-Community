package instance

import (
	"context"
	"errors"
	"io/fs"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/moby/moby/client"
	"gorm.io/gorm"
)

// Called under provisionMu, shared with dispatch and reconciliation. An old
// withdrawal without confirmation must never turn into a process signal.
func requestTrainingCancel(ctx context.Context, db *gorm.DB, inst *model.Instance, r *model.TrainingRun) error {
	if r.DirectoryID != value(inst.WorkDirectoryID) || r.Container != value(inst.ContainerId) || value(inst.ContainerStatus) != "running" || value(inst.NodeId) != int64(r.NodeID) {
		return errTraining
	}
	node, err := containerNode(ctx, inst)
	if err != nil {
		return errTraining
	}
	cli, err := dockerService.CreateDockerClient(node)
	if err != nil {
		return errTraining
	}
	defer cli.Close()
	exec, err := cli.ExecInspect(ctx, r.ExecID, client.ExecInspectOptions{})
	if err != nil || !exec.Running || exec.ID != r.ExecID || exec.ContainerID != r.Container {
		return errTraining
	}
	info, err := cli.Inspect(ctx, r.Container)
	if err != nil || !runningTrainingContainer(info, r.Container) || info.State.StartedAt != r.Boot || !trainingDevicesMatch(r, inst, info) {
		return errTraining
	}

	// Commit intent before exposing the marker. Reconciliation can restore a
	// missing marker after a crash, but only for this same live exec and boot.
	r.CancelRequested, r.Status, r.Action, r.Result = true, "unknown", "keep", "已请求取消，等待进程退出"
	claim := db.Model(r).Where("finished_at IS NULL AND claimed = ? AND cancel_requested = ? AND exec_id = ?", false, false, r.ExecID).
		Select("CancelRequested", "Status", "Action", "Result").Updates(r)
	if claim.Error != nil || claim.RowsAffected != 1 {
		return errTraining
	}
	return signalTrainingCancel(ctx, r)
}

func signalTrainingCancel(ctx context.Context, r *model.TrainingRun) error {
	scope, err := OpenWorkDirectory(ctx, r.DirectoryID, r.OwnerID, false)
	if err != nil {
		return err
	}
	defer scope.Close()
	name := "medai-" + r.Run + ".cancel"
	if err = scope.Create(name, false); errors.Is(err, fs.ErrExist) {
		if file, statErr := scope.Stat(name); statErr == nil && file.Mode().IsRegular() {
			return nil
		}
	}
	return err
}
