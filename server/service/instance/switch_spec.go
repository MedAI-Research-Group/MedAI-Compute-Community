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
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/google/uuid"
)

type SwitchRequest struct {
	CPUCores      *int64            `json:"cpuCores,omitempty"`
	MemoryGb      *int64            `json:"memoryGb,omitempty"`
	SwitchRunning bool              `json:"switchRunning,omitempty"`
	GPUChoices    []model.GPUChoice `json:"gpuChoices,omitempty"`
	KeepSpec      bool              `json:"keepSpec,omitempty"`
	Force         bool              `json:"force"`
	AllowBorrow   bool              `json:"allowBorrow"`
	InstanceID    uint              `json:"instanceId" binding:"required"`
	GPUs          *int64            `json:"gpus" binding:"required,min=0"`
	Action        string            `json:"action" binding:"required,oneof=preview confirm cancel"`
	Token         string            `json:"token"`
}

type SwitchPreview struct {
	IdleShells    int                `json:"idleShells"`
	Processes     []SwitchProcess    `json:"processes,omitempty"`
	ForceRequired bool               `json:"forceRequired,omitempty"`
	PublicGPUs    int                `json:"publicGPUs"`
	BorrowedGPUs  int                `json:"borrowedGPUs"`
	Terminals     int                `json:"terminals"`
	SSHSessions   int                `json:"sshSessions"`
	Target        model.ResourceSpec `json:"target"`
	Delta         amounts            `json:"delta"`
	Running       bool               `json:"running"`
	Token         string             `json:"token"`
	Expires       time.Time          `json:"expires"`
}

type switchHold struct {
	CPU, Memory            int64
	Choices                []model.GPUChoice
	KeepSpec               bool
	demand                 *demandReview
	Blockers               []switchProcessID
	BorrowedGPUs           int
	Owner, Actor           uint
	Node                   int64
	Expires                time.Time
	Extra                  amounts
	Devices                []string
	Token, CID, Run, State string
	Target                 model.ResourceSpec
}

// provisionMu serializes these short, revocable holds. Process restart
// invalidates every outstanding confirmation without touching any container.
var switchPreviews = map[uint]switchHold{}
var errSwitchChanged = errors.New("切换预留已过期或实例状态已变化，请重新预览")
var errSwitchBusy = errors.New("发现运行任务或无法核实活动，请保存检查点并结束任务后重试")

func expireSwitchPreviews() {
	now := time.Now()
	for id, h := range switchPreviews {
		if !now.Before(h.Expires) {
			delete(switchPreviews, id)
		}
	}
}

func reserveSwitchQuota(accounts map[uint]*quotaAccount, exclude uint) {
	expireSwitchPreviews()
	for id, h := range switchPreviews {
		if a := accounts[h.Owner]; id != exclude && a != nil {
			a.Reserved.CPU += h.Extra.CPU
			a.Reserved.MemoryGiB += h.Extra.MemoryGiB
			a.Reserved.GPU += h.Extra.GPU
			a.Reserved.Running += h.Extra.Running
		}
	}
}

func reserveSwitchPreviews(nodes map[int64]*nodeResources, exclude uint) {
	expireSwitchPreviews()
	applySwitchReservations(nodes, exclude)
}

func applySwitchReservations(nodes map[int64]*nodeResources, exclude uint) {
	now := time.Now()
	for id, h := range switchPreviews {
		if !now.Before(h.Expires) {
			continue
		}
		if r := nodes[h.Node]; id != exclude && r != nil {
			r.reserve(instanceSpec{ResourceSpec: model.ResourceSpec{CpuCores: h.Extra.CPU, MemoryGb: h.Extra.MemoryGiB, GpuCount: int64(len(h.Devices))}}, h.Devices)
		}
	}
}

func selectSwitchDevices(free *nodeResources, spec instanceSpec, prior []string) ([]string, error) {
	if err := free.checkCapacity(spec); err != nil {
		return nil, err
	}
	ids := free.chooseGPUDevices(spec)
	if free.canBind(spec, prior) && free.cost(prior) == free.cost(ids) {
		return prior, nil
	}
	if !free.canBind(spec, ids) {
		return nil, ErrNodeCapacity
	}
	return ids, nil
}

func switchAdmission(ctx context.Context, inst *model.Instance, node *computenode.ComputeNode, spec instanceSpec) ([]string, error) {
	if node.DeletedAt.Valid || !value(node.IsOnShelf) || value(node.DockerAddress) != localDockerAddress {
		return nil, errors.New("换配需要已上架的本机节点")
	}
	if err := checkComputeQuota(ctx, uint(value(inst.UserId)), inst.ID, spec); err != nil {
		return nil, err
	}
	free, err := remainingResources(ctx, []computenode.ComputeNode{*node}, inst.ID)
	if err != nil {
		return nil, err
	}
	spec.SystemDiskGb, spec.DataDiskGb = 0, 0
	r := free[int64(node.ID)]
	return r.admitDevices(ctx, uint(value(inst.UserId)), spec, inst.GPUDeviceIDs)
}

func switchPreset(current model.ResourceSpec, node *computenode.ComputeNode, gpus int64) (instanceSpec, error) {
	if gpus < 0 || gpus > 2 {
		return instanceSpec{}, errors.New("请选择无卡、单卡或双卡规格")
	}
	s := model.ResourceSpec{Name: []string{"无卡开发", "单卡训练", "双卡训练"}[gpus], CpuCores: []int64{4, 12, 24}[gpus], GpuCount: gpus, SystemDiskGb: current.SystemDiskGb, DataDiskGb: current.DataDiskGb}
	s.MemoryGb = 2 * s.CpuCores
	if gpus > 0 {
		s.GpuModel = value(node.GpuName)
		if s.GpuModel == "" {
			return instanceSpec{}, fmt.Errorf("%w：节点未配置 GPU 型号", ErrNodeCapacity)
		}
	}
	return instanceSpec{ResourceSpec: s, mode: model.SpecCustom}, nil
}

func checkSwitchUser(ctx context.Context, id, authority uint) error {
	var u system.SysUser
	denied := errors.New("账号权限已变化，请重新登录")
	if id == 0 || global.GVA_DB.WithContext(ctx).First(&u, id).Error != nil {
		return denied
	}
	if u.ExternalSub != nil && utils.ReconcileComputeGrant(ctx, &u) != nil {
		return denied
	}
	member := u.AuthorityId == system.MedAIMemberAuthority && u.ComputeRole == "member"
	if !u.ComputeAccessEnabled() || authority != 0 && u.AuthorityId != authority || !member && u.AuthorityId != system.MedAIAdminAuthority {
		return denied
	}
	return nil
}

func SwitchSpec(ctx context.Context, actor, authority uint, req SwitchRequest) (SwitchPreview, error) {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	var out SwitchPreview
	expireSwitchPreviews()
	h, ok := switchPreviews[req.InstanceID]
	if req.GPUs == nil || *req.GPUs < 0 || !req.KeepSpec && *req.GPUs > 2 || req.InstanceID == 0 || actor == 0 {
		return out, errSwitchChanged
	}
	// A launch must never become a live switch if the instance starts meanwhile.
	// Only a live switch can ask for the existing process interruption flow.
	cpu, memory := value(req.CPUCores), value(req.MemoryGb)
	if req.CPUCores != nil || req.MemoryGb != nil || req.SwitchRunning {
		if req.KeepSpec || (req.Force && !req.SwitchRunning) || int64(len(req.GPUChoices)) != *req.GPUs {
			return out, errSwitchChanged
		}
		if err := validateComputeSize(cpu, memory); err != nil {
			return out, err
		}
	}
	if req.Force && (authority != system.MedAIAdminAuthority || req.Action != "confirm") {
		return out, errors.New("仅管理员可在检查资源后确认强制切换")
	}
	if req.Action != "preview" {
		if !ok || h.Token != req.Token || h.Actor != actor || h.Target.GpuCount != *req.GPUs {
			return out, errSwitchChanged
		}
		delete(switchPreviews, req.InstanceID)
		if req.Action == "cancel" {
			return out, nil
		}
		if req.Action != "confirm" || h.CPU != cpu || h.Memory != memory || h.KeepSpec != req.KeepSpec || !slices.Equal(req.GPUChoices, h.Choices) {
			return out, errSwitchChanged
		}
		if req.Force != (len(h.Blockers) > 0) {
			return out, errors.New("请重新检查进程并确认中断风险")
		}
		var finish func()
		ctx, finish = trackSwitch(ctx, actor, req.InstanceID, h.Token)
		defer finish()
	} else if ok && h.Actor != actor {
		return out, errors.New("该实例正在等待确认")
	} else if ok {
		delete(switchPreviews, req.InstanceID)
	}
	if req.Action == "preview" {
		h = switchHold{CPU: cpu, Memory: memory, Choices: slices.Clone(req.GPUChoices), KeepSpec: req.KeepSpec}
	}
	ctx = WithGPUChoices(ctx, h.Choices)
	if err := checkSwitchUser(ctx, actor, authority); err != nil {
		return out, err
	}
	return prepareSwitch(WithGPUBorrowing(ctx, req.AllowBorrow), req.InstanceID, *req.GPUs, cpu == 0 || req.SwitchRunning, actor, authority, req.Action == "preview", h)
}

// SwitchSpecLocked is used by admission jobs which already hold provisionMu
// and have validated their owner and interruption policy.
func SwitchSpecLocked(ctx context.Context, id uint, gpus int64, allowRunning bool) error {
	return switchSpecLocked(ctx, id, gpus, allowRunning, switchHold{})
}

func switchSpecLocked(ctx context.Context, id uint, gpus int64, allowRunning bool, hold switchHold) error {
	expireSwitchPreviews()
	if _, held := switchPreviews[id]; held {
		return errors.New("该实例正在等待切换确认")
	}
	_, err := prepareSwitch(ctx, id, gpus, allowRunning, 0, 0, false, hold)
	return err
}

func prepareSwitch(ctx context.Context, id uint, gpus int64, allowRunning bool, actor, authority uint, preview bool, h switchHold) (SwitchPreview, error) {
	var inst model.Instance
	var out SwitchPreview
	db := global.GVA_DB.WithContext(ctx)
	if id == 0 || db.First(&inst, id).Error != nil || value(inst.ContainerId) == "" || inst.ProvisionedSpec == nil || value(inst.UserId) <= 0 {
		return out, errSwitchChanged
	}
	if h.demand != nil && !h.demand.matches(inst) {
		return out, errSwitchChanged
	}
	owner := uint(*inst.UserId)
	if actor != 0 && authority != system.MedAIAdminAuthority && owner != actor {
		return out, errSwitchChanged
	}
	if err := checkSwitchSettled(ctx, inst.ID); err != nil {
		return out, err
	}
	if err := checkSwitchUser(ctx, owner, 0); err != nil {
		return out, err
	}
	node, err := containerNode(ctx, &inst)
	if err != nil {
		return out, err
	}
	var spec instanceSpec
	if h.KeepSpec {
		if gpus <= 0 || inst.ProvisionedSpec.GpuCount != gpus || len(h.Choices) == 0 {
			return out, errSwitchChanged
		}
		spec, err = storedInstanceSpec(db, inst)
	} else {
		spec, err = switchPreset(*inst.ProvisionedSpec, node, gpus)
		if h.CPU > 0 {
			spec.CpuCores, spec.MemoryGb = h.CPU, h.Memory
			spec.Name = fmt.Sprintf("%d 核 · %d GiB · %d 张 GPU", h.CPU, h.Memory, gpus)
		}
	}
	if err != nil {
		return out, err
	}
	state, devices, err := reconcileState(ctx, &inst, node)
	if err != nil {
		return out, err
	}
	running := state == "running"
	if h.demand != nil && !running {
		return out, errSwitchChanged
	}
	// Custom requests specify the exact state the user saw in the dialog.
	if h.CPU > 0 && running != allowRunning {
		return out, errSwitchChanged
	}
	if running && !allowRunning || !running && state != "exited" && state != "stopped" && state != "created" || !slices.Equal(devices, inst.GPUDeviceIDs) {
		return out, errSwitchChanged
	}
	old := *inst.ProvisionedSpec
	sameSpec := running && old.GpuCount == gpus && old.CpuCores == spec.CpuCores && old.MemoryGb == spec.MemoryGb
	if sameSpec && len(h.Choices) == 0 {
		return out, errors.New("已在使用该规格")
	}
	if running && old.GpuCount > 0 && gpus > 0 && len(h.Choices) > 0 {
		if err := checkShortRestart(ctx, &inst, node); err != nil {
			return out, err
		}
	}
	ids, err := switchAdmission(ctx, &inst, node, spec)
	if err != nil {
		return out, err
	}
	if sameSpec && slices.Equal(ids, devices) {
		return out, errors.New("已在使用所选显卡")
	}
	if gpus > 0 && actor != 0 {
		owners, _, err := gpuSharingRows(db, node.ID, gpuNow(ctx))
		if err != nil {
			return out, err
		}
		counts := countGPUs(owners, owner, ids)
		out.PublicGPUs, out.BorrowedGPUs = counts.PublicGPUs, counts.BorrowedGPUs
		if !preview && out.BorrowedGPUs > h.BorrowedGPUs {
			return out, errSwitchChanged
		}
	}
	run := ""
	var processes switchProcesses
	if running {
		if h.demand != nil {
			run, err = h.demand.review(ctx, inst, node)
		} else if actor == 0 {
			run, err = switchActivity(ctx, &inst, node)
		} else {
			run, err = inspectSwitchActivity(ctx, &inst, node, &processes)
		}
		if err != nil {
			return out, err
		}
		if !preview && !slices.Equal(h.Blockers, processes.blockers) {
			return out, errSwitchChanged
		}
		out.IdleShells = processes.idle
		out.Processes = processes.summary()
		if len(processes.blockers) > 0 {
			if authority != system.MedAIAdminAuthority {
				return out, errors.New("请保存检查点并结束下列进程，再重新检查资源")
			}
			out.ForceRequired = true
		}
	}
	cid := *inst.ContainerId
	if preview {
		delta := amounts{CPU: spec.CpuCores, MemoryGiB: spec.MemoryGb, GPU: gpus, Running: 1}
		extraIDs := []string{}
		if running {
			delta.CPU -= old.CpuCores
			delta.MemoryGiB -= old.MemoryGb
			delta.GPU -= old.GpuCount
			delta.Running = 0
		}
		for _, d := range ids {
			if !running || !slices.Contains(devices, d) {
				extraIDs = append(extraIDs, d)
			}
		}
		out.Target, out.Delta, out.Running = spec.ResourceSpec, delta, running
		out.Token, out.Expires = uuid.NewString(), time.Now().Add(time.Minute)
		if running {
			activityMu.Lock()
			out.Terminals = terminals[id]
			out.SSHSessions = sessions[id] - terminals[id]
			activityMu.Unlock()
		}
		switchPreviews[id] = switchHold{
			CPU: h.CPU, Memory: h.Memory,
			Choices: h.Choices, KeepSpec: h.KeepSpec, Blockers: processes.blockers, BorrowedGPUs: out.BorrowedGPUs,
			Owner: owner, Actor: actor, Node: int64(node.ID), Expires: out.Expires,
			Extra:   amounts{CPU: max(0, delta.CPU), MemoryGiB: max(0, delta.MemoryGiB), GPU: max(0, delta.GPU), Running: delta.Running},
			Devices: extraIDs, Token: out.Token, CID: cid, Run: run, State: state, Target: out.Target,
		}
		return out, nil
	}
	if actor != 0 && (h.Owner != owner || h.CID != cid || h.State != state || h.Run != run || h.Node != int64(node.ID) || h.Target != spec.ResourceSpec || !time.Now().Before(h.Expires)) {
		return out, errSwitchChanged
	}
	err = withVerifiedActivation(ctx, &inst, node, false, func() error {
		if actor != 0 {
			if err := checkSwitchUser(ctx, actor, authority); err != nil {
				return err
			}
			if !time.Now().Before(h.Expires) {
				return errSwitchChanged
			}
		}
		return replaceContainer(ctx, &inst, node, spec, ids, run, h)
	})
	return out, err
}

func switchActivity(ctx context.Context, inst *model.Instance, node *computenode.ComputeNode) (string, error) {
	return inspectSwitchActivity(ctx, inst, node, nil)
}

func inspectSwitchActivity(ctx context.Context, inst *model.Instance, node *computenode.ComputeNode, manual *switchProcesses) (string, error) {
	var pending int64
	query := global.GVA_DB.WithContext(ctx).Model(&model.TrainingRun{}).Where("instance_id = ? AND finished_at IS NULL", inst.ID)
	if manual == nil {
		query = query.Where("claimed = ?", false)
	}
	if d := trainingDispatchFrom(ctx); d != nil && d.run.InstanceID == inst.ID {
		query = query.Where("id <> ?", d.run.ID)
	}
	if query.Count(&pending).Error != nil {
		return "", errSwitchBusy
	}
	if pending != 0 {
		if manual != nil {
			return "", fmt.Errorf("有 %d 个未结束的训练任务，请在训练记录中核对并结束后重试", pending)
		}
		return "", errSwitchBusy
	}
	sample := sampleActivity(ctx, node, *inst.ContainerId, inst.ProvisionedSpec.GpuCount, &ContainerStats{}, manual)
	if sample.Run == "" || sample.CPUTime == nil || sample.IO == nil || sample.Tasks == nil || *sample.Tasks && (manual == nil || len(manual.blockers) == 0) {
		if manual != nil {
			return "", errors.New("无法核实实例进程或资源读数，请稍后重新检查")
		}
		return "", errSwitchBusy
	}
	if d := trainingDispatchFrom(ctx); d != nil {
		if sample.Run != d.run.Boot || value(inst.ContainerId) != d.run.Container ||
			!currentTrainingGrant(ctx, global.GVA_DB.WithContext(ctx), &d.run) {
			return "", errSwitchChanged
		}
	}
	return sample.Run, nil
}
