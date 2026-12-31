package instance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

const localDockerAddress = "unix:///var/run/docker.sock"

type nodeResources struct {
	environment                       GPUEnvironment
	inventoryAt                       time.Time
	node                              *computenode.ComputeNode
	cpu, memory, systemDisk, dataDisk int64
	gpuCount, perCardMemory           int64
	cards                             []GPUCard
	owners                            map[string]model.GPUOwnership
	holds                             map[string]model.GPURecall
	reason                            string
	gpuUnavailable                    bool
}

func (r *nodeResources) gpuSlots(spec instanceSpec) int64 {
	if r.gpuUnavailable || spec.MemoryCapacity > r.perCardMemory || spec.SupportMemorySplit {
		return 0
	}
	var count int64
	for _, card := range r.cards {
		if card.State == "available" {
			count++
		}
	}
	return count
}

func (r *nodeResources) chooseGPUDevices(spec instanceSpec) []string {
	if r.gpuSlots(spec) < spec.GpuCount {
		return nil
	}
	var devices []string
	for _, card := range r.cards {
		if int64(len(devices)) >= spec.GpuCount {
			break
		}
		if card.State == "available" {
			devices = append(devices, card.UUID)
		}
	}
	return devices
}

func (r *nodeResources) card(uuid string) *GPUCard {
	for i := range r.cards {
		if r.cards[i].UUID == uuid {
			return &r.cards[i]
		}
	}
	return nil
}

func (r *nodeResources) canBind(spec instanceSpec, devices []string) bool {
	if int64(len(devices)) != spec.GpuCount || r.gpuSlots(spec) < spec.GpuCount {
		return false
	}
	seen := map[string]bool{}
	for _, id := range devices {
		card := r.card(id)
		if seen[id] || card == nil || card.State != "available" {
			return false
		}
		seen[id] = true
	}
	return true
}

func computeReleased(status string) bool {
	switch status {
	case "exited", "stopped", "dead", "created":
		return true
	}
	return false
}

func (r *nodeResources) reserve(spec instanceSpec, devices []string) {
	r.cpu = max(0, r.cpu-spec.CpuCores)
	r.memory = max(0, r.memory-spec.MemoryGb)
	r.systemDisk = max(0, r.systemDisk-spec.SystemDiskGb)
	r.dataDisk = max(0, r.dataDisk-spec.DataDiskGb)
	r.claim(spec.GpuCount, devices, "reserved", "临时保留")
}

func (r *nodeResources) claim(count int64, devices []string, state, reason string) {
	if int64(len(devices)) != count {
		r.freeze("设备数量或归属不明")
		return
	}
	for _, id := range devices {
		card := r.card(id)
		if card == nil || card.State == "reserved" || card.State == "allocated" {
			r.freeze("设备身份未知或重复分配")
			return
		}
		card.State, card.Reason = state, reason
	}
}

func (r *nodeResources) freeze(reason string) {
	if !r.gpuUnavailable {
		r.reason = reason
	}
	r.gpuUnavailable = true
}

func (r *nodeResources) availableGpuMemory() int64 {
	if r.gpuSlots(instanceSpec{}) > 0 {
		return r.perCardMemory
	}
	return 0
}

func (s *InstanceService) GetAvailableNodes(ctx context.Context, requested model.Instance, meta SchedulingRequestMeta) ([]AvailableNode, error) {
	provisionMu.Lock()
	defer provisionMu.Unlock()

	spec, err := resolveInstanceSpec(global.GVA_DB.WithContext(ctx), requested)
	if err != nil {
		return nil, err
	}
	if !spec.onShelf {
		return nil, fmt.Errorf("产品规格未上架")
	}
	if err := checkDiskAllowance(global.GVA_DB.WithContext(ctx), uint(value(requested.UserId)), spec.SystemDiskGb); err != nil {
		return nil, err
	}
	// A CPU-only installation has no GPU candidates, even for legacy
	// administrators whose old containers have no recorded resource spec.
	if spec.GpuCount > 0 && !meta.Explain {
		var count int64
		if err := global.GVA_DB.WithContext(ctx).Model(&computenode.ComputeNode{}).Where("is_on_shelf = ? AND docker_address = ? AND gpu_count >= ?", true, localDockerAddress, spec.GpuCount).Count(&count).Error; err != nil {
			return nil, err
		}
		if count == 0 {
			return []AvailableNode{}, nil
		}
	}
	if err := checkComputeQuota(ctx, uint(value(requested.UserId)), 0, spec); err != nil {
		return nil, err
	}
	owner := uint(value(requested.UserId))
	db := global.GVA_DB.WithContext(ctx)
	member, err := selfServiceOwner(db, owner)
	if err != nil {
		return nil, err
	}
	if member {
		if _, err := runtimeIdentity(db, owner); err != nil {
			return nil, err
		}
		if err := memberCreationReady(ctx, owner, spec); err != nil {
			return nil, err
		}
	}
	nodes, err := availableNodes(ctx, spec, requested.SpecId, meta, 0, owner)
	if err == nil && len(nodes) > 0 && spec.SystemDiskGb > 0 {
		if err := SystemDiskReady(ctx); err != nil {
			return nil, err
		}
	}
	return nodes, err
}

func availableNodes(ctx context.Context, spec instanceSpec, specID *int64, meta SchedulingRequestMeta, selected, owner uint) ([]AvailableNode, error) {
	if spec.DataDiskGb > 0 {
		return nil, fmt.Errorf("共享工作区暂不支持单实例数据盘配额，请选择不设配额的规格")
	}
	startAt := time.Now()
	version, state, rule := chooseStrategy(meta)
	db := global.GVA_DB.WithContext(ctx)
	var localNodes []computenode.ComputeNode
	if err := db.Where("is_on_shelf = ? AND docker_address = ?", true, localDockerAddress).Find(&localNodes).Error; err != nil {
		return nil, err
	}

	remaining, err := remainingResources(ctx, localNodes, 0)
	if err != nil {
		return nil, err
	}
	var shortfalls []error
	nodes := make([]AvailableNode, 0, len(localNodes))
	for _, node := range localNodes {
		free := remaining[int64(node.ID)]
		free.forMember(owner, borrowing(ctx))
		if err := free.checkCapacity(spec); err != nil {
			if meta.Explain {
				shortfalls = append(shortfalls, fmt.Errorf("节点 #%d %w", node.ID, err))
			}
			if node.ID == selected {
				return nil, err
			}
			continue
		}
		availableGpu := free.gpuSlots(spec)
		ids := free.chooseGPUDevices(spec)
		if choices := gpuChoices(ctx); choices != nil && node.ID == selected {
			ids, err = free.selectedDevices(spec, choices, owner)
			if err != nil {
				return nil, err
			}
		}
		preview := countGPUs(free.owners, owner, ids)
		if selected == 0 && borrowing(ctx) && spec.GpuCount > 0 {
			preview.issue(borrowScope{owner, owner, node.ID, 0, "create"})
		}
		nodes = append(nodes, AvailableNode{
			BorrowPreview: preview,
			ID:            node.ID, Name: value(node.Name), Region: value(node.Region), PublicIp: value(node.PublicIp),
			GpuName: value(node.GpuName), GpuCount: free.gpuCount, AvailableGpu: availableGpu,
			MemoryCapacity: free.availableGpuMemory(),
			Cpu:            strconv.FormatInt(value(node.Cpu), 10), AvailableCpu: free.cpu,
			Memory: strconv.FormatInt(value(node.Memory), 10), AvailableMemory: free.memory,
			SystemDisk: strconv.FormatInt(value(node.SystemDisk), 10), AvailableSystemDisk: free.systemDisk,
			DataDisk: strconv.FormatInt(value(node.DataDisk), 10), AvailableDataDisk: free.dataDisk,
			gpuDeviceIDs: ids,
		})
	}

	nodes, scores := scoreAndSortNodes(nodes, version, state, rule, pcdnSchedulerRuntime.isCircuitOpened())
	pcdnSchedulerRuntime.recordAndEvaluate(nodes, nil, time.Since(startAt))
	specKey := spec.mode
	if spec.mode == model.SpecPreset {
		specKey = strconv.FormatInt(value(specID), 10)
	}
	writeSchedulingTraceLog(specKey, version, state, rule, meta, scores, len(nodes), nil)
	if len(nodes) == 0 && len(shortfalls) > 0 {
		return nil, errors.Join(shortfalls...)
	}
	return nodes, nil
}

func remainingResources(ctx context.Context, localNodes []computenode.ComputeNode, exclude uint) (map[int64]*nodeResources, error) {
	remaining, err := resourcesBeforeQueue(ctx, localNodes, exclude)
	if err != nil {
		return nil, err
	}
	if err := reserveQueue(ctx, remaining, exclude); err != nil {
		return nil, err
	}
	if exclude == 0 {
		for _, r := range remaining {
			reconcileInterruptedProbes(global.GVA_DB.WithContext(ctx), r, gpuNow(ctx))
		}
	}
	return remaining, nil
}

func resourcesBeforeQueue(ctx context.Context, localNodes []computenode.ComputeNode, exclude uint) (map[int64]*nodeResources, error) {
	return collectResources(ctx, localNodes, exclude, true)
}

func collectResources(ctx context.Context, localNodes []computenode.ComputeNode, exclude uint, reconcile bool) (map[int64]*nodeResources, error) {
	db := global.GVA_DB.WithContext(ctx)
	remaining := make(map[int64]*nodeResources, len(localNodes))
	for index := range localNodes {
		node := &localNodes[index]
		remaining[int64(node.ID)] = &nodeResources{
			node:          node,
			cpu:           max(0, value(node.Cpu)),
			memory:        max(0, value(node.Memory)),
			systemDisk:    max(0, value(node.SystemDisk)),
			dataDisk:      max(0, value(node.DataDisk)),
			gpuCount:      max(0, value(node.GpuCount)),
			perCardMemory: max(0, value(node.MemoryCapacity)),
		}
	}

	var instances []model.Instance
	if err := db.Where("node_id IS NOT NULL").Order("id").Find(&instances).Error; err != nil {
		return nil, err
	}
	var excludeCID string
	for _, inst := range instances {
		if inst.ID == exclude {
			excludeCID = value(inst.ContainerId)
		}
	}
	for _, r := range remaining {
		if r.gpuCount > 0 {
			r.probeGPUs(ctx, excludeCID)
			var err error
			r.owners, r.holds, err = gpuSharingRows(db, r.node.ID, gpuNow(ctx))
			if err != nil {
				return nil, err
			}
			var controls []model.GPUControl
			if err := db.Where("node_id = ?", r.node.ID).Find(&controls).Error; err != nil {
				r.freeze("无法确认 GPU 隔离与复验预留")
			}
			for _, control := range controls {
				for i := range r.cards {
					c := &r.cards[i]
					if strings.EqualFold(control.UUID, c.UUID) {
						ApplyGPUControl(c, control.Isolated, control.Probe, control.Reason)
						c.RequestsPaused = control.RequestsPaused
						c.probeAttempt, c.probeStarted = control.Attempt, control.StartedAt
						c.verifiedAttempt = control.VerifiedAttempt
						c.ProbeFailure = control.Failure
						c.ConsecutiveFailures = control.ConsecutiveFailures
						c.CanRelease = control.Isolated && control.Probe == "" && c.Verification == "passed" &&
							control.VerifiedAttempt != "" && c.Proof.Attempt == control.VerifiedAttempt
					}
				}
			}
			for i := range r.cards {
				c := &r.cards[i]
				if c.Verification == "passed" && c.Probe == "" && !c.Isolated && !c.matchesVerifiedAttempt() {
					ApplyGPUControl(c, false, "failed", "")
					c.ProbeFailure = "证明与管理器最新复验记录不符，需重新验证"
				}
			}
			var count int64
			if err := db.Model(&computenode.ComputeNode{}).Where("docker_address = ? AND gpu_count > 0", localDockerAddress).Count(&count).Error; err != nil {
				return nil, err
			}
			if count != 1 || value(r.node.DockerAddress) != localDockerAddress {
				r.freeze("专用引擎必须唯一对应一个 GPU 节点")
			}
		}
	}
	for _, inst := range instances {
		if inst.ID == exclude {
			continue
		}
		id := *inst.NodeId
		resources := remaining[id]
		if resources == nil {
			continue
		}
		if inst.ProvisionedSpec == nil && inst.SpecId == nil && inst.SpecMode != model.SpecCustom && value(inst.ContainerId) == "" {
			continue
		}
		readSpec := inspectInstanceSpec
		if reconcile {
			readSpec = recordLegacySpec
		}
		reservation, err := readSpec(ctx, db, &inst, resources.node)
		if err != nil {
			return nil, fmt.Errorf("无法核对实例 %d 的资源占用: %w", inst.ID, err)
		}
		status := value(inst.ContainerStatus)
		if status != "creating" && value(inst.ContainerId) != "" {
			var devices []string
			if reconcile {
				status, devices, err = reconcileState(ctx, &inst, resources.node)
			} else {
				status, devices, err = dockerService.readAllocation(ctx, resources.node, value(inst.ContainerId), nil, false)
				if err != nil || status == "" {
					status = "unknown"
				}
			}
			if err != nil && status != "unknown" {
				return nil, err
			}
			if status == "unknown" && reservation.GpuCount > 0 {
				resources.freeze("无法核实实例设备归属")
			}
			if !computeReleased(status) && status != "unknown" && !slices.Equal(devices, inst.GPUDeviceIDs) {
				resources.freeze("引擎设备与实例记录不一致")
			}
		}
		if computeReleased(status) && (reservation.GpuCount == 0 || (status != "dead" && value(inst.ContainerId) != "")) {
			reservation.CpuCores, reservation.MemoryGb, reservation.GpuCount = 0, 0, 0
			inst.GPUDeviceIDs = nil
		}
		if reservation.GpuCount > 0 && status == "running" && value(inst.ContainerId) != "" {
			for _, id := range inst.GPUDeviceIDs {
				if c := resources.card(id); c != nil {
					if c.container != value(inst.ContainerId) {
						resources.freeze("引擎活动授权与实例不符")
					} else {
						c.instanceID = inst.ID
					}
				}
			}
			resources.claim(reservation.GpuCount, inst.GPUDeviceIDs, "allocated", fmt.Sprintf("实例 #%d 运行中", inst.ID))
			reservation.GpuCount = 0
			resources.reserve(reservation, nil)
		} else {
			resources.reserve(reservation, inst.GPUDeviceIDs)
		}
	}

	for _, r := range remaining {
		for i := range r.cards {
			c := &r.cards[i]
			if c.State != "available" {
				continue
			}
			if _, ok := r.owners[c.UUID]; len(r.owners) > 0 && !ok {
				c.State, c.Reason = "unknown", "GPU 归属未匹配，请管理员核对设备 UUID"
			} else if h, ok := r.holds[c.UUID]; ok {
				c.State, c.Reason = "reserved", "收回中，等待核实设备释放"
				if h.Status == "held" {
					c.Reason = "贡献者专属预留"
					if !c.RequestsPaused {
						c.State = "held"
					}
				}
			} else if c.RequestsPaused {
				c.State, c.Reason = "paused", "管理员已暂停申请"
			}
		}
	}
	if err := applyHostHolds(db, remaining); err != nil {
		return nil, err
	}
	if reconcile {
		reserveSwitchPreviews(remaining, exclude)
	} else {
		applySwitchReservations(remaining, exclude)
	}
	return remaining, nil
}

type SpecNodeCapacity struct {
	ID                  uint   `json:"id"`
	Name                string `json:"name"`
	GpuCount            int64  `json:"gpuCount"`
	AvailableGpu        int64  `json:"availableGpu"`
	AvailableCpu        int64  `json:"availableCpu"`
	AvailableMemory     int64  `json:"availableMemory"`
	AvailableSystemDisk int64  `json:"availableSystemDisk"`
	Reason              string `json:"reason,omitempty"`
}

// SpecCapacity deliberately skips account admission, scheduler scoring, grant
// issuance and reconciliation. Keep shortfalls in the result, including zeros.
func (s *InstanceService) SpecCapacity(ctx context.Context, specID int64) ([]SpecNodeCapacity, error) {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	spec, err := resolveInstanceSpec(db, model.Instance{SpecId: &specID})
	if err != nil {
		return nil, err
	}
	if !spec.onShelf {
		return nil, errors.New("产品规格未上架")
	}
	var nodes []computenode.ComputeNode
	if err := db.Where("is_on_shelf = ? AND docker_address = ?", true, localDockerAddress).Order("id").Find(&nodes).Error; err != nil {
		return nil, err
	}
	free, err := collectResources(ctx, nodes, 0, false)
	if err != nil {
		return nil, err
	}
	if err := reserveQueue(ctx, free, 0); err != nil {
		return nil, err
	}
	rows := make([]SpecNodeCapacity, 0, len(nodes))
	for _, node := range nodes {
		r := free[int64(node.ID)]
		row := SpecNodeCapacity{
			ID: node.ID, Name: value(node.Name), GpuCount: r.gpuCount,
			AvailableGpu: r.gpuSlots(instanceSpec{}), AvailableCpu: r.cpu,
			AvailableMemory: r.memory, AvailableSystemDisk: r.systemDisk,
		}
		if spec.DataDiskGb > 0 {
			row.Reason = "共享工作区暂不支持单实例数据盘配额"
		} else if err := r.checkCapacity(spec); err != nil {
			row.Reason = err.Error()
		}
		rows = append(rows, row)
	}
	return rows, nil
}
