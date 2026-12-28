package instance

import (
	"context"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

type demandReview struct {
	source  model.Instance
	run     string
	claim   func() bool
	claimed bool
	sample  model.ActivitySample
}

var errDemandChanged = errors.New("用卡需求已变化")

// Caller holds provisionMu. Only the last check before stopping the source
// may consume the request. Do not retry or fall back to stopping the instance.
func releaseDemandIdle(ctx context.Context, inst model.Instance, run string, claim func() bool) (status, reason string) {
	d := &demandReview{source: inst, run: run, claim: claim}
	if run == "" || claim == nil || !d.matches(inst) {
		return "skipped", "unknown_state"
	}
	err := switchSpecLocked(ctx, inst.ID, 0, true, switchHold{demand: d})
	switch {
	case err == nil && d.claimed:
		return "released", "gpu_returned"
	case d.claimed || errors.Is(err, errSwitchRecovery):
		return "failed", "switch_unverified"
	case errors.Is(err, errDemandChanged):
		return "skipped", "demand_changed"
	case errors.Is(err, errSwitchBusy):
		return "skipped", "activity_changed"
	case errors.Is(err, errSwitchChanged):
		return "skipped", "run_changed"
	default:
		return "failed", "switch_unverified"
	}
}

func (d *demandReview) matches(inst model.Instance) bool {
	return inst.ID != 0 && inst.ID == d.source.ID && value(inst.ContainerStatus) == "running" &&
		value(inst.UserId) > 0 && value(inst.UserId) == value(d.source.UserId) &&
		value(inst.NodeId) > 0 && value(inst.NodeId) == value(d.source.NodeId) &&
		value(inst.ContainerId) != "" && value(inst.ContainerId) == value(d.source.ContainerId) &&
		inst.ProvisionedSpec != nil && inst.ProvisionedSpec.GpuCount > 0 &&
		inst.ProvisionedSpec.GpuCount == int64(len(inst.GPUDeviceIDs)) && slices.Equal(inst.GPUDeviceIDs, d.source.GPUDeviceIDs)
}

// Use host readings for every UUID. Running nvidia-smi inside the source
// would itself add CPU time and I/O to the short interval under review.
func demandGPUsQuiet(ids []string) bool {
	raw, err := gpuFile(os.Getenv("MEDAI_GPU_INVENTORY_FILE"), 20*time.Second)
	if err != nil {
		return false
	}
	cards, err := parseGPUCards(raw)
	if err != nil {
		return false
	}
	quiet := 0
	for _, card := range cards {
		if slices.Contains(ids, card.UUID) && card.State == "available" && card.Utilization == 0 && card.UsedMiB == 0 {
			quiet++
		}
	}
	return quiet == len(ids)
}

// Inspect before preparing the candidate and again after preparation. The
// observations are local to this review and cannot create or consume a reminder.
func (d *demandReview) review(ctx context.Context, inst model.Instance, node *computenode.ComputeNode) (string, error) {
	cid := value(inst.ContainerId)
	stats, err := dockerService.GetContainerStats(ctx, node, cid, false)
	if err != nil || stats == nil {
		return "", errSwitchBusy
	}
	s := SampleActivity(ctx, node, cid, inst.ProvisionedSpec.GpuCount, stats)
	if s.Run != d.run {
		return "", errSwitchChanged
	}
	if !demandGPUsQuiet(inst.GPUDeviceIDs) {
		return "", errSwitchBusy
	}
	s.GPUState, s.GPU, s.GPUMemory = "available", new(float64), new(float64)
	if !d.quiet(ctx, inst, s) {
		return "", errSwitchBusy
	}
	d.sample = s
	return d.run, nil
}

func (d *demandReview) quiet(ctx context.Context, inst model.Instance, s model.ActivitySample) bool {
	activityMu.Lock()
	defer activityMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	p, err := idlePolicy(db)
	if err != nil || slices.Contains(p.ExemptIDs, inst.ID) || sessions[inst.ID] != 0 {
		return false
	}
	var current model.Instance
	if db.First(&current, inst.ID).Error != nil || !d.matches(current) {
		return false
	}
	var jobs int64
	if db.Model(&model.TrainingRun{}).Where("instance_id = ? AND finished_at IS NULL", inst.ID).Count(&jobs).Error != nil || jobs != 0 {
		return false
	}
	a, err := activityFor(db, inst)
	if err != nil || len(a.History) == 0 || s.CPUTime == nil {
		return false
	}
	prev := a.History[len(a.History)-1]
	if prev.CPUTime == nil || prev.Run != d.run || !s.At.After(prev.At) {
		return false
	}
	includeIntervalCPU(prev, &s)
	if !d.sample.At.IsZero() && d.sample.At.Before(s.At) {
		if a.LastUsed != nil && !a.LastUsed.Before(d.sample.At) {
			return false
		}
		includeIntervalCPU(d.sample, &s)
		if value(d.sample.IO) != value(s.IO) {
			return false
		}
	}
	a.History = []model.ActivitySample{prev, s}
	return shutdownQuiet(a, time.Now(), d.run)
}

func (d *demandReview) commit(ctx context.Context, inst model.Instance, node *computenode.ComputeNode) error {
	if _, run, err := shutdownRun(ctx, inst, node); err != nil || run != d.run {
		return errSwitchChanged
	}
	// The queue may take locks or inspect Docker. Never hold activityMu here.
	if !d.claim() {
		return errDemandChanged
	}
	d.claimed = true
	if _, run, err := shutdownRun(ctx, inst, node); err != nil || run != d.run {
		return errSwitchChanged
	}
	if !demandGPUsQuiet(inst.GPUDeviceIDs) || !d.quiet(ctx, inst, d.sample) {
		return errSwitchBusy
	}
	return nil
}
