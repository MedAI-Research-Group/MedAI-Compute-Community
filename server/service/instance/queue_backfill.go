package instance

import (
	"context"
	"slices"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// An estimate never grants capacity. Only confirmed releases can admit the
// waiting job. Leave two minutes for the scheduler tick and shutdown checks.
func canBackfill(r model.GPURequest, now, limit time.Time) bool {
	return r.ShortJob && r.EndsAt != nil && r.EndsAt.After(now.Add(6*time.Minute)) && !r.EndsAt.Add(2*time.Minute).After(limit)
}

// Count only explicitly interruptible plans still bound to the current run.
// Unknown end times cannot justify delaying the first protected request.
func estimateQueueStart(ctx context.Context, db *gorm.DB, now time.Time, node computenode.ComputeNode, free *nodeResources, target instanceSpec) time.Time {
	var plans []model.ShutdownPlan
	if free.gpuUnavailable || db.Where("status = ? AND interrupt = ? AND at > ?", "pending", true, now).Order("at").Find(&plans).Error != nil {
		return time.Time{}
	}
	cards, cpu, mem := free.gpuSlots(target), free.cpu, free.memory
	choices := gpuChoices(ctx)
	if len(choices) > 0 {
		cards = 0
		for _, card := range free.cards {
			if card.State == "available" && slices.Contains(choices, card.choice()) {
				cards++
			}
		}
	}
	for _, plan := range plans {
		var inst model.Instance
		if db.Where("id = ? AND user_id = ? AND node_id = ? AND container_status = ?", plan.InstanceID, plan.OwnerID, node.ID, "running").First(&inst).Error != nil || inst.ProvisionedSpec == nil || len(inst.GPUDeviceIDs) == 0 {
			continue
		}
		key, _, err := shutdownRun(ctx, inst, &node)
		if err != nil || key != plan.RunKey {
			continue
		}
		for _, id := range inst.GPUDeviceIDs {
			if c := free.card(id); c != nil && c.State != "ineligible" && (len(choices) == 0 || slices.Contains(choices, c.choice())) {
				cards++
			}
		}
		cpu += inst.ProvisionedSpec.CpuCores
		mem += inst.ProvisionedSpec.MemoryGb
		if cards >= target.GpuCount && cpu >= target.CpuCores && mem >= target.MemoryGb {
			return plan.At
		}
	}
	return time.Time{}
}

// Persist the opted-in shutdown and the new binding in one transaction.
func queueShutdown(ctx context.Context, next model.Instance) (*model.ShutdownPlan, error) {
	a, _ := ctx.Value(queueAdmissionKey{}).(queueAdmission)
	if a.shortUntil == nil {
		return nil, nil
	}
	node, err := containerNode(ctx, &next)
	if err != nil {
		return nil, err
	}
	key, _, err := shutdownRun(ctx, next, node)
	if err != nil || !a.shortUntil.After(time.Now().Add(5*time.Minute)) {
		return nil, errPlan
	}
	return &model.ShutdownPlan{InstanceID: next.ID, OwnerID: uint(value(next.UserId)), RunKey: key, Revision: uuid.NewString(), At: a.shortUntil.UTC(), HardDeadline: a.shortUntil, Interrupt: true, Status: "pending", Reason: "短任务已同意到点关机"}, nil
}
