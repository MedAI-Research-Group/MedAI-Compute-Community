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
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpuguard"
)

func checkSwitchSettled(ctx context.Context, id uint) error {
	var pending int64
	if global.GVA_DB.WithContext(ctx).Model(&model.SwitchHandoff{}).Where("instance_id = ?", id).Count(&pending).Error != nil || pending != 0 {
		return errSwitchRecovery
	}
	if err := global.GVA_DB.WithContext(ctx).Model(&model.GPURecall{}).Where("instance_id = ? AND status = ?", id, "pending").Count(&pending).Error; err != nil {
		return err
	}
	if pending != 0 {
		return errors.New("显卡收回待核实，请稍后重试")
	}
	return nil
}

// Only a shortage of otherwise compatible GPUs can be resolved by queueing.
var ErrGPUShortage = fmt.Errorf("%w：GPU 资源不足", ErrNodeCapacity)

func (r *nodeResources) checkCapacity(spec instanceSpec) error {
	if guard := gpuguard.Read(false); guard != nil && (guard.State == "maintenance" || spec.GpuCount > 0 && guard.State != "healthy") {
		return fmt.Errorf("%w：%s", ErrNodeCapacity, guard.Reason)
	}
	for _, limit := range []struct {
		name, unit string
		need, free int64
	}{
		{"CPU", "核", spec.CpuCores, r.cpu}, {"内存", "GiB", spec.MemoryGb, r.memory},
		{"系统盘", "GiB", spec.SystemDiskGb, r.systemDisk}, {"数据盘", "GiB", spec.DataDiskGb, r.dataDisk},
	} {
		if limit.need > limit.free {
			return fmt.Errorf("%w：%s 申请 %d %s，可用 %d %s，缺少 %d %s。请释放资源或稍后重试", ErrNodeCapacity, limit.name, limit.need, limit.unit, limit.free, limit.unit, limit.need-limit.free, limit.unit)
		}
	}
	if spec.GpuCount > 0 && r.gpuUnavailable {
		return fmt.Errorf("%w：节点暂停新增 GPU 分配，请联系管理员或选择无卡环境", ErrNodeCapacity)
	}
	if spec.GpuCount > 0 {
		free := r.gpuSlots(spec)
		if spec.GpuModel != "" && spec.GpuModel != value(r.node.GpuName) {
			return fmt.Errorf("%w：GPU 型号不符合实例要求，请核对配置", ErrNodeCapacity)
		}
		if free < spec.GpuCount {
			if spec.GpuCount > r.gpuCount || spec.MemoryCapacity > r.perCardMemory || spec.SupportMemorySplit {
				return fmt.Errorf("%w：GPU 数量或显存不符合实例要求，请核对配置", ErrNodeCapacity)
			}
			return fmt.Errorf("%w：申请 %d 张，可用 %d 张。请释放资源或稍后重试", ErrGPUShortage, spec.GpuCount, free)
		}
	}
	return nil
}

// Keep the reservation durable across process interruption. All admission and
// reconciliation paths share the same lock as create and delete.
func (s *InstanceService) changeContainerState(ctx context.Context, id, action string, admin bool) error {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	inst, node, err := s.getInstanceAndNode(id)
	if err != nil {
		return err
	}
	if err := checkSwitchSettled(ctx, inst.ID); err != nil {
		return err
	}
	delete(switchPreviews, inst.ID)
	apply := func() error { return applyContainerState(ctx, inst, node, action) }
	if action == "stop" {
		return apply()
	}
	// Reject stale consent before opening the workspace. Selection is checked
	// again against the actual engine binding immediately before activation.
	if borrowing(ctx) && inst.ProvisionedSpec != nil && inst.ProvisionedSpec.GpuCount > 0 {
		plan, err := powerGPUs(ctx, inst, node)
		if err != nil {
			return err
		}
		if err := checkBorrow(ctx, uint(value(inst.UserId)), node.ID, inst.ID, action, plan.BorrowedGPUs, false); err != nil {
			return err
		}
	}
	// Remote compute-only containers have no local storage to migrate. Verify
	// that neither the registry nor Docker exposes a workspace or dataset.
	if admin && value(node.DockerAddress) != localDockerAddress && inst.WorkDirectoryID == nil && len(inst.MountedDatasets) == 0 && len(inst.DatasetMounts) == 0 && len(inst.ModelMounts) == 0 && inst.ProvisionedSpec != nil && inst.ProvisionedSpec.SystemDiskGb == 0 {
		if _, err := runtimeIdentity(global.GVA_DB, uint(value(inst.UserId))); err != nil {
			return err
		}
		cli, err := dockerService.CreateDockerClient(node)
		if err != nil {
			return errMemberMounts
		}
		defer cli.Close()
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		c, err := cli.Inspect(check, value(inst.ContainerId))
		if err != nil || c.ID == "" || c.ID != value(inst.ContainerId) || c.HostConfig == nil || len(c.Mounts) != 0 || len(c.HostConfig.Binds) != 0 || len(c.HostConfig.Mounts) != 0 || len(c.HostConfig.VolumesFrom) != 0 {
			return errMemberMounts
		}
		return apply()
	}
	unmeteredAdmin := admin && !inst.MigratedLegacy && legacyAdminStorage(ctx, uint(value(inst.UserId)))
	err = withVerifiedActivation(ctx, inst, node, unmeteredAdmin, apply)
	// Administrators may operate another account’s instance but must not
	// receive its private version IDs or paths in activation errors.
	if actor, ok := ctx.Value(confirmationKey{}).(borrowConfirmation); admin && ok && inst.HasPrivateModels() &&
		!inst.CanReadContainer(actor.actor, false) && (errors.Is(err, errModelMount) || errors.Is(err, errMemberMounts)) {
		return errors.New("实例启动失败，请联系归属账号核对私有模型及实例状态")
	}
	return err
}

func checkShortRestart(ctx context.Context, inst *model.Instance, node *computenode.ComputeNode) error {
	var plan model.ShutdownPlan
	if err := global.GVA_DB.WithContext(ctx).Where("instance_id = ? AND status = ?", inst.ID, "pending").Find(&plan).Error; err != nil {
		return errPlan
	}
	restoreShortDeadline(&plan)
	if plan.HardDeadline != nil {
		key, _, err := shutdownRun(ctx, *inst, node)
		if err != nil || key == plan.RunKey {
			return errors.New("短任务不能直接重启，请先关机释放资源")
		}
	}
	return nil
}

func applyContainerState(ctx context.Context, inst *model.Instance, node *computenode.ComputeNode, action string) error {
	cid := value(inst.ContainerId)
	if cid == "" {
		return fmt.Errorf("容器ID为空")
	}
	before, devices, err := reconcileState(ctx, inst, node)
	if err != nil {
		return err
	}
	next, want := "stopping", "exited"
	if action != "stop" {
		if before != "running" && before != "exited" && before != "stopped" && before != "created" {
			return fmt.Errorf("暂时无法核实容器可启动状态，请刷新后重试或联系管理员")
		}
		if action == "start" && before == "running" {
			if gpuChoices(ctx) != nil {
				return errSwitchChanged
			}
			return nil
		}
		if action == "restart" && before == "running" && len(inst.GPUDeviceIDs) > 0 {
			if err := checkShortRestart(ctx, inst, node); err != nil {
				return err
			}
		}
		if node.DeletedAt.Valid || !value(node.IsOnShelf) {
			return fmt.Errorf("节点未上架，请联系管理员")
		}
		spec, err := recordLegacySpec(ctx, global.GVA_DB.WithContext(ctx), inst, node)
		if err != nil {
			return err
		}
		free, err := remainingResources(ctx, []computenode.ComputeNode{*node}, inst.ID)
		if err != nil {
			return err
		}
		if !slices.Equal(devices, inst.GPUDeviceIDs) {
			return errors.New("引擎设备与实例记录不一致，请联系管理员核对设备")
		}
		if err := checkComputeQuota(ctx, uint(value(inst.UserId)), inst.ID, spec); err != nil {
			return err
		}
		compute := spec
		compute.SystemDiskGb, compute.DataDiskGb = 0, 0
		owner := uint(value(inst.UserId))
		ids, err := free[int64(node.ID)].admitDevices(ctx, owner, compute, devices)
		if err != nil {
			return err
		}
		counts := countGPUs(free[int64(node.ID)].owners, owner, ids)
		if err := checkBorrow(ctx, owner, node.ID, inst.ID, action, counts.BorrowedGPUs, true); err != nil {
			return err
		}
		if !slices.Equal(ids, devices) {
			if before == "running" {
				return errors.New("运行中设备状态异常，请先保存检查点并停止实例")
			}
			return replaceContainer(ctx, inst, node, spec, ids, "", switchHold{})
		}
		next, want = "starting", "running"
		if action == "restart" {
			next = "restarting"
		}
	} else if computeReleased(before) {
		return nil
	}
	if err := global.GVA_DB.WithContext(ctx).Model(inst).Update("container_status", next).Error; err != nil {
		return err
	}
	return finishContainerState(ctx, inst, node, action, want)
}

// Caller holds provisionMu and has persisted the transitional state.
func finishContainerState(ctx context.Context, inst *model.Instance, node *computenode.ComputeNode, action, want string) error {
	cid := value(inst.ContainerId)
	var err error
	switch action {
	case "start":
		err = dockerService.StartContainer(ctx, node, cid)
	case "restart":
		err = dockerService.RestartContainer(ctx, node, cid)
	case "stop":
		err = dockerService.StopContainer(ctx, node, cid)
	}
	verify, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	after, devices, verifyErr := reconcileContainer(verify, inst, node, want == "running")
	if err != nil || verifyErr != nil {
		return errors.Join(err, verifyErr)
	}
	if want == "running" && !slices.Equal(devices, inst.GPUDeviceIDs) {
		return errors.New("启动后的实际设备与预留不符，请联系管理员核对")
	}
	if after != want && !(action == "stop" && computeReleased(after)) {
		return fmt.Errorf("容器状态为 %s，请稍后重试", after)
	}
	return nil
}

func reconcileState(ctx context.Context, inst *model.Instance, node *computenode.ComputeNode) (string, []string, error) {
	// Capacity and scheduling checks should not touch user files.
	return reconcileContainer(ctx, inst, node, false)
}

func reconcileContainer(ctx context.Context, inst *model.Instance, node *computenode.ComputeNode, syncLinks bool) (string, []string, error) {
	// Only recovery can transition a pending instance and its binding together.
	if value(inst.ContainerStatus) == "creating" {
		return "creating", inst.GPUDeviceIDs, errProvisionUnknown
	}
	var workspace *model.Instance
	if syncLinks {
		workspace = inst
	}
	status, devices, err := dockerService.inspectAllocation(ctx, node, value(inst.ContainerId), workspace)
	if err != nil || status == "" {
		status = "unknown"
		err = fmt.Errorf("暂时无法核实容器状态，保留资源，请稍后重试")
	}
	if len(inst.GPUDeviceIDs) > 0 {
		transition := "pending"
		if computeReleased(status) {
			transition = "released"
		} else if status == "running" && slices.Equal(devices, inst.GPUDeviceIDs) {
			transition = "running"
		}
		if ledgerErr := SyncGPUAllocation(global.GVA_DB.WithContext(ctx), *inst, time.Now(), transition); ledgerErr != nil {
			return "", nil, errors.New("无法核实 GPU 分配记录，请稍后重试")
		}
	}
	if status != value(inst.ContainerStatus) {
		if updateErr := global.GVA_DB.Model(inst).Update("container_status", status).Error; updateErr != nil {
			return "", nil, updateErr
		}
	}
	return status, devices, err
}
