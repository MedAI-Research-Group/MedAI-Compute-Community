package instance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	registry "github.com/flipped-aurora/gin-vue-admin/server/service/imageregistry"
	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

var errSwitchHealth = errors.New("新环境未通过启动、设备或挂载检查")
var errSwitchRecovery = errors.New("交接状态待核实，原环境已保留，请联系管理员，勿手动启动旧容器")

func checkSwitchImage(ctx context.Context, image string, nodeID uint) error {
	// Queue claims must recheck the training report even after admission.
	if _, queued := ctx.Value(queueAdmissionKey{}).(queueAdmission); queued || trainingDispatchFrom(ctx) != nil {
		return registry.CheckImage(imageregistry.ImageRegistry{Address: &image}, nodeID)
	}
	return registry.CheckExistingImage(image, nodeID)
}

// Called under provisionMu with verified bind paths pinned. Create a stopped
// candidate first, so an incompatible image or invalid limits cannot stop work.
func replaceContainer(ctx context.Context, inst *model.Instance, node *computenode.ComputeNode, spec instanceSpec, ids []string, run string, hold switchHold) (err error) {
	if value(node.DockerAddress) != localDockerAddress || inst.ProvisionedSpec == nil || spec.SystemDiskGb <= 0 || inst.WorkDirectoryID == nil {
		return errMemberMounts
	}
	cli, err := dockerService.CreateDockerClient(node)
	if err != nil {
		return err
	}
	defer cli.Close()
	oldID := value(inst.ContainerId)
	trainingRun, _ := ctx.Value(trainingSwitchKey{}).(*model.TrainingRun)
	if trainingRun != nil && (run == "" || run != trainingRun.Boot || oldID != trainingRun.Container) {
		return errSwitchChanged
	}
	old, err := cli.Inspect(ctx, oldID)
	if err != nil || old.ID != oldID || old.State == nil || old.Config == nil || old.HostConfig == nil || !probeImageID.MatchString(old.Image) || old.State.Running != (run != "") || run != "" && old.State.StartedAt != run {
		return errSwitchChanged
	}
	if spec.GpuCount > 0 {
		if err := checkSwitchImage(ctx, old.Image, node.ID); err != nil {
			return fmt.Errorf("训练镜像验证失败：%w", err)
		}
	}
	cfg, host := *old.Config, *old.HostConfig
	if host.Privileged || len(host.Devices) > 0 || len(host.DeviceCgroupRules) > 0 || host.Runtime == "nvidia" || host.AutoRemove || len(host.VolumesFrom) > 0 || len(host.Binds) > 0 || len(host.Mounts) != len(old.Mounts) {
		return errMemberMounts
	}
	sourceGPUs := 0
	if verifiedSwitchDevices(old.HostConfig.DeviceRequests, inst.GPUDeviceIDs) {
		sourceGPUs = len(inst.GPUDeviceIDs)
	}
	// A stopped container's previous cards may now belong to someone else.
	var sourceIDs []string
	if run != "" {
		sourceIDs = inst.GPUDeviceIDs
	}
	if len(sourceIDs)+len(ids) > 0 {
		defer dashboardSwitch(node.ID, sourceIDs, ids)()
	}
	uid := runtimeIDBase + int(value(inst.UserId))
	if run != "" {
		// Run before creating a candidate or stopping any user process. The
		// admission and activity checks below must still run after preflight.
		deadline := hold.Expires
		if deadline.IsZero() {
			deadline = time.Now().Add(time.Minute)
		}
		check, cancel := context.WithDeadline(ctx, deadline)
		err = preflightSwitchLayer(check, cli, oldID, uid, sourceGPUs)
		cancel()
		if err != nil {
			return err
		}
	}
	switchStage(ctx, "preparing")
	cfg.Image = old.Image
	if cfg.Labels == nil {
		cfg.Labels = map[string]string{}
	}
	cfg.Labels["medai.switch.previous"] = oldID
	cfg.Env = slices.DeleteFunc(cfg.Env, func(s string) bool { return strings.HasPrefix(s, "NVIDIA_VISIBLE_DEVICES=") })
	visible := "void"
	host.DeviceRequests = nil
	if spec.GpuCount > 0 {
		visible = strings.Join(ids, ",")
		host.DeviceRequests = []container.DeviceRequest{{Driver: "nvidia", DeviceIDs: ids, Capabilities: [][]string{{"gpu"}}}}
	}
	cfg.Env = append(cfg.Env, "NVIDIA_VISIBLE_DEVICES="+visible)
	host.NanoCPUs = spec.CpuCores * 1e9
	host.Memory = spec.MemoryGb << 30
	if host.MemorySwap > 0 {
		host.MemorySwap = host.Memory
	}
	handoff := model.SwitchHandoff{InstanceID: inst.ID, NodeID: value(inst.NodeId), UserID: value(inst.UserId), WorkDirectoryID: *inst.WorkDirectoryID, SourceID: oldID, CandidateName: workspaceContainerPrefix + "switch-" + uuid.NewString()}
	if !host.RestartPolicy.IsNone() || global.GVA_DB.WithContext(ctx).Create(&handoff).Error != nil {
		return errSwitchRecovery
	}
	stopped, committed := false, false
	defer func() {
		if !committed {
			switchStage(ctx, "rollback")
			err = rollbackSwitch(cli, handoff, inst, node, stopped, err)
		}
	}()
	result, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{Config: &cfg, HostConfig: &host, Name: handoff.CandidateName})
	if err != nil || result.ID == "" {
		return errors.New("无法创建新环境，请核对镜像、磁盘和引擎状态")
	}
	candidate := result.ID
	if err = advanceSwitch(ctx, &handoff, candidate, false); err != nil {
		return err
	}
	next := *inst
	next.ContainerId = &candidate
	next.GPUDeviceIDs = ids
	next.ProvisionedSpec = &spec.ResourceSpec
	next.ContainerStatus = ptr("starting")
	if spec.mode == model.SpecCustom {
		next.SpecId = nil
		next.SpecMode = model.SpecCustom
		next.CustomSpec = model.CustomSpec{CustomSpecName: spec.Name, CustomCpuCores: spec.CpuCores, CustomMemoryGb: spec.MemoryGb, CustomGpuCount: spec.GpuCount, CustomGpuModel: spec.GpuModel, CustomSystemDiskGb: spec.SystemDiskGb, CustomDataDiskGb: spec.DataDiskGb, CustomMemoryCapacity: spec.MemoryCapacity, CustomSupportMemorySplit: spec.SupportMemorySplit}
	}
	if err = verifyLayer(ctx, cli, candidate, spec.SystemDiskGb); err != nil {
		return err
	}
	if _, err = CheckNetworkIsolation(ctx, cli, candidate); err != nil {
		return err
	}
	inspect, err := cli.Inspect(ctx, candidate)
	if err != nil || !sameSwitchConfig(old, inspect, candidate, spec) || inspect.State == nil || inspect.State.Running || inspect.State.Status != "created" {
		return errSwitchHealth
	}
	if !verifiedSwitchDevices(inspect.HostConfig.DeviceRequests, ids) {
		return errSwitchHealth
	}
	if run != "" {
		fresh, e := switchAdmission(ctx, inst, node, spec)
		if e != nil {
			return e
		}
		if !slices.Equal(fresh, ids) {
			return errSwitchChanged
		}
		if err = checkSwitchUser(ctx, uint(value(inst.UserId)), 0); err != nil {
			return err
		}
		var manual *switchProcesses
		if hold.Actor != 0 {
			manual = &switchProcesses{}
		}
		var current string
		if hold.demand != nil {
			current, e = hold.demand.review(ctx, *inst, node)
		} else {
			current, e = inspectSwitchActivity(ctx, inst, node, manual)
		}
		if e != nil {
			return e
		}
		if current != run || manual != nil && !slices.Equal(hold.Blockers, manual.blockers) {
			return errSwitchChanged
		}
		if len(hold.Blockers) > 0 {
			if err = checkSwitchUser(ctx, hold.Actor, system.MedAIAdminAuthority); err != nil {
				return err
			}
		}
		if !hold.Expires.IsZero() && !time.Now().Before(hold.Expires) {
			return errSwitchChanged
		}
		if trainingRun != nil {
			if err = checkTrainingSwitch(ctx, global.GVA_DB.WithContext(ctx), cli, inst, trainingRun); err != nil {
				return err
			}
		}
		if hold.demand != nil {
			if err = hold.demand.commit(ctx, *inst, node); err != nil {
				return err
			}
		}
		switchStage(ctx, "stopping")
		if hold.demand != nil {
			// The final review already reserved the stopping state with the claim.
			inst.ContainerStatus = ptr("stopping")
			err = finishContainerState(ctx, inst, node, "stop", "exited")
		} else {
			err = applyContainerState(ctx, inst, node, "stop")
		}
		if err != nil {
			// A timeout can arrive after the daemon has already stopped the source.
			check, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			state, _, e := reconcileState(check, inst, node)
			stopped = e == nil && computeReleased(state)
			return err
		}
		stopped = true
	}
	before, _, err := reconcileState(ctx, inst, node)
	if err != nil || !computeReleased(before) {
		return errSwitchChanged
	}
	if err = transferSwitchLayer(ctx, cli, oldID, candidate, uid, sourceGPUs); err != nil {
		return err
	}
	if err = checkSwitchUser(ctx, uint(value(inst.UserId)), 0); err != nil {
		return err
	}
	fresh, err := switchAdmission(ctx, inst, node, spec)
	if err != nil {
		return err
	}
	if !slices.Equal(ids, fresh) {
		return errSwitchChanged
	}
	source, inspectErr := cli.Inspect(ctx, oldID)
	if inspectErr != nil || !switchStopped(source, oldID) {
		return errSwitchChanged
	}
	// A long transfer may have consumed the remaining grant or reservation.
	if d := trainingDispatchFrom(ctx); d != nil && d.run.Cards == 2 {
		db := global.GVA_DB.WithContext(ctx)
		if len(ids) != 2 || ids[0] == ids[1] || !currentTrainingGrant(ctx, db, &d.run) || trainingWindow(ctx, db, &d.run, d.request, time.Now().UTC()) != nil {
			return errSwitchChanged
		}
	}
	// A start timeout can still mean the process wrote data. Persist intent first.
	switchStage(ctx, "starting")
	if err = advanceSwitch(ctx, &handoff, candidate, true); err != nil {
		return err
	}
	if _, err = cli.ContainerStart(ctx, candidate, client.ContainerStartOptions{}); err != nil {
		return errSwitchHealth
	}
	if err = waitSwitchHealthy(ctx, cli, old, candidate, spec); err != nil {
		return err
	}
	state, devices, err := dockerService.inspectAllocation(ctx, node, candidate, nil)
	if err != nil || state != "running" || !slices.Equal(devices, ids) {
		return errSwitchHealth
	}
	next.ContainerStatus = ptr("running")
	switchStage(ctx, "committing")
	if err = commitSwitch(ctx, handoff, &next, hold.demand); err != nil {
		return err
	}
	committed = true
	cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if e := cli.Remove(cleanup, oldID, client.ContainerRemoveOptions{}); e != nil && !errdefs.IsNotFound(e) {
		global.GVA_LOG.Warn("换配完成，旧容器待清理", zap.Uint("instance", inst.ID), zap.String("container", oldID))
	}
	return nil
}

func publishSwitch(ctx context.Context, previous string, next *model.Instance) error {
	return publishSwitchTx(global.GVA_DB.WithContext(ctx), previous, next)
}

func publishSwitchTx(db *gorm.DB, previous string, next *model.Instance) error {
	result := db.Model(&model.Instance{}).
		Where("id = ? AND container_id = ? AND node_id = ? AND user_id = ? AND work_directory_id = ?", next.ID, previous, next.NodeId, next.UserId, next.WorkDirectoryID).
		Select("ContainerId", "ContainerStatus", "GPUDeviceIDs", "ProvisionedSpec", "SpecId", "SpecMode", "CustomSpecName", "CustomCpuCores", "CustomMemoryGb", "CustomGpuModel", "CustomGpuCount", "CustomMemoryCapacity", "CustomSystemDiskGb", "CustomDataDiskGb", "CustomSupportMemorySplit").Updates(next)
	if result.Error != nil || result.RowsAffected != 1 {
		return errSwitchChanged
	}
	return nil
}

func verifiedSwitchDevices(requests []container.DeviceRequest, ids []string) bool {
	if len(ids) == 0 {
		return len(requests) == 0
	}
	return len(requests) == 1 && requests[0].Driver == "nvidia" && requests[0].Count == 0 && slices.Equal(requests[0].DeviceIDs, ids)
}

func sameSwitchConfig(old, c container.InspectResponse, id string, spec instanceSpec) bool {
	if c.ID != id || c.Image != old.Image || c.Config == nil || c.Config.User != old.Config.User || c.HostConfig == nil || c.HostConfig.Memory != spec.MemoryGb<<30 || c.HostConfig.NanoCPUs != spec.CpuCores*1e9 || !slices.Equal(c.HostConfig.GroupAdd, old.HostConfig.GroupAdd) || len(c.Mounts) != len(old.Mounts) {
		return false
	}
	for _, m := range old.Mounts {
		if !slices.ContainsFunc(c.Mounts, func(n container.MountPoint) bool {
			return n.Type == "bind" && n.Source == m.Source && n.Destination == m.Destination && n.RW == m.RW
		}) {
			return false
		}
	}
	return true
}

func waitSwitchHealthy(ctx context.Context, cli *engine.Client, old container.InspectResponse, id string, spec instanceSpec) error {
	check, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		select {
		case <-check.Done():
			return errSwitchHealth
		case <-time.After(300 * time.Millisecond):
		}
		c, err := cli.Inspect(check, id)
		if err != nil || !sameSwitchConfig(old, c, id, spec) || c.State == nil || !c.State.Running || c.State.Status != "running" || c.State.Paused || c.State.Restarting {
			return errSwitchHealth
		}
		if c.State.Health == nil || c.State.Health.Status == "healthy" {
			if d := trainingDispatchFrom(ctx); d != nil {
				if !runningTrainingContainer(c, id) || old.ID != d.run.Container || id == old.ID || c.Image != d.run.Image {
					return errSwitchHealth
				}
				d.container, d.boot = id, c.State.StartedAt
			}
			return nil
		}
		if c.State.Health.Status != "starting" {
			return errSwitchHealth
		}
	}
}
