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
	"gorm.io/gorm"
)

type demandReview struct {
	idleCandidate
	host      *model.HostGPUHold
	request   *model.GPURequest
	needed    func() bool
	published model.GPURequest
	sample    model.ActivitySample
}

var errDemandChanged = errors.New("用卡需求已变化")

// A background storage check must not count as an interactive file access.
type demandStorageCheck struct{}

// Caller holds provisionMu. Only the last check before stopping the source
// may consume the request. Do not retry or fall back to stopping the instance.
func (d *demandReview) release(ctx context.Context) (status, reason string) {
	if d.run == "" || !d.matches(d.source) {
		return "skipped", "unknown_state"
	}
	ctx = context.WithValue(ctx, demandStorageCheck{}, d.source.ID)
	err := switchSpecLocked(ctx, d.source.ID, 0, true, switchHold{demand: d})
	switch {
	case err == nil && d.published.ID != 0:
		*d.request = d.published
		return "released", "gpu_returned"
	case d.request.IdleClaim != nil || errors.Is(err, errSwitchRecovery):
		return "failed", "switch_unverified"
	case errors.Is(err, errDemandChanged):
		return "skipped", "demand_changed"
	case errors.Is(err, errSwitchBusy):
		return "skipped", "activity_changed"
	case errors.Is(err, errSwitchChanged):
		return "skipped", "run_changed"
	case errors.Is(err, ErrNodeCapacity), errors.Is(err, ErrQuota):
		return "skipped", "capacity_or_group_protected"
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

// Each inspection is local to this review and cannot consume a reminder.
func (d *demandReview) review(ctx context.Context, inst model.Instance, node *computenode.ComputeNode) (string, error) {
	s, err := d.observe(ctx, inst, node)
	if err != nil {
		return "", err
	}
	activityMu.Lock()
	defer activityMu.Unlock()
	if !d.quiet(ctx, inst, s) {
		return "", errSwitchBusy
	}
	d.sample = s
	return d.run, nil
}

func (d *demandReview) observe(ctx context.Context, inst model.Instance, node *computenode.ComputeNode) (model.ActivitySample, error) {
	cid := value(inst.ContainerId)
	stats, err := dockerService.GetContainerStats(ctx, node, cid, false)
	if err != nil || stats == nil {
		return model.ActivitySample{}, errSwitchBusy
	}
	s := SampleActivity(ctx, node, cid, inst.ProvisionedSpec.GpuCount, stats)
	if s.Run != d.run {
		return model.ActivitySample{}, errSwitchChanged
	}
	if !demandGPUsQuiet(inst.GPUDeviceIDs) {
		return model.ActivitySample{}, errSwitchBusy
	}
	s.GPUState, s.GPU, s.GPUMemory = "available", new(float64), new(float64)
	return s, nil
}

// Caller holds activityMu through the decision and any stop reservation.
func (d *demandReview) quiet(ctx context.Context, inst model.Instance, s model.ActivitySample) bool {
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
	if !d.sample.At.IsZero() {
		if !s.At.After(d.sample.At) {
			return false
		}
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
	// Rebuilding capacity may block on Docker. Sample again afterwards and
	// consume the durable claim only when all safety checks have passed.
	if !d.needed() {
		return errDemandChanged
	}
	s, err := d.observe(ctx, inst, node)
	if err != nil {
		return err
	}
	if _, run, err := shutdownRun(ctx, inst, node); err != nil || run != d.run {
		return errSwitchChanged
	}
	activityMu.Lock()
	defer activityMu.Unlock()
	if !d.quiet(ctx, inst, s) {
		return errSwitchBusy
	}
	r := d.request
	if d.host != nil {
		return global.GVA_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if !hostClaimCurrent(tx, *d.host) {
				return errDemandChanged
			}
			return markStopping(tx, inst)
		})
	}
	err = global.GVA_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.GPURequest{}).
			Where("id = ? AND version = ? AND status = 'queued' AND finished_at IS NULL AND idle_candidate = ? AND idle_claim IS NULL", r.ID, r.Version, r.IdleCandidate).
			Update("idle_claim", d.claimAllocationID)
		if result.Error != nil || result.RowsAffected != 1 {
			return errDemandChanged
		}
		return markStopping(tx, inst)
	})
	if err != nil {
		return errDemandChanged
	}
	r.IdleClaim = &d.claimAllocationID
	return nil
}
