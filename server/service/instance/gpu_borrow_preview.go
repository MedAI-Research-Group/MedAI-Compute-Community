package instance

import (
	"context"
	"errors"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/google/uuid"
)

type BorrowPreview struct {
	PublicGPUs   int    `json:"publicGPUs"`
	BorrowedGPUs int    `json:"borrowedGPUs"`
	BorrowToken  string `json:"borrowToken,omitempty"`
}

func countGPUs(owners map[string]model.GPUOwnership, owner uint, ids []string) (p BorrowPreview) {
	for _, id := range ids {
		switch owners[id].OwnerID {
		case 0:
			p.PublicGPUs++
		case owner:
		default:
			p.BorrowedGPUs++
		}
	}
	return
}

type borrowScope struct {
	actor, owner, node, instance uint
	action                       string
}

type borrowPlan struct {
	token   string
	limit   int
	expires time.Time
}

// Guarded by provisionMu. A preview grants no capacity and only the latest
// preview for this actor and operation can authorize a manual loan.
var borrowPlans = map[borrowScope]borrowPlan{}
var errBorrowChanged = errors.New("借用数量增加或确认已失效，请重新预览并确认")

func (p *BorrowPreview) issue(scope borrowScope) {
	for key, plan := range borrowPlans {
		if !time.Now().Before(plan.expires) {
			delete(borrowPlans, key)
		}
	}
	p.BorrowToken = uuid.NewString()
	borrowPlans[scope] = borrowPlan{p.BorrowToken, p.BorrowedGPUs, time.Now().Add(5 * time.Minute)}
}

type borrowConfirmation struct {
	actor uint
	token string
}
type confirmationKey struct{}

func WithBorrowConfirmation(ctx context.Context, allow bool, actor uint, token string) context.Context {
	return context.WithValue(WithGPUBorrowing(ctx, allow), confirmationKey{}, borrowConfirmation{actor, token})
}

func checkBorrow(ctx context.Context, owner, node, instance uint, action string, borrowed int, consume bool) error {
	if borrowed == 0 {
		return nil
	}
	c, _ := ctx.Value(confirmationKey{}).(borrowConfirmation)
	scope := borrowScope{c.actor, owner, node, instance, action}
	plan := borrowPlans[scope]
	if !borrowing(ctx) || c.token == "" || plan.token != c.token {
		return errBorrowChanged
	}
	if consume {
		delete(borrowPlans, scope)
	}
	if !time.Now().Before(plan.expires) || borrowed > plan.limit {
		return errBorrowChanged
	}
	return nil
}

func (s *InstanceService) PreviewPower(ctx context.Context, id, action string, actor uint) (BorrowPreview, error) {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	inst, node, err := s.getInstanceAndNode(id)
	if err != nil {
		return BorrowPreview{}, err
	}
	if inst.ProvisionedSpec == nil {
		if _, err := recordLegacySpec(ctx, global.GVA_DB.WithContext(ctx), inst, node); err != nil {
			return BorrowPreview{}, err
		}
	}
	p, err := powerGPUs(ctx, inst, node)
	if err != nil {
		return BorrowPreview{}, err
	}
	p.issue(borrowScope{actor, uint(value(inst.UserId)), node.ID, inst.ID, action})
	return p, nil
}

func powerGPUs(ctx context.Context, inst *model.Instance, node *computenode.ComputeNode) (BorrowPreview, error) {
	if inst.ProvisionedSpec == nil {
		return BorrowPreview{}, errBorrowChanged
	}
	if err := checkSwitchSettled(ctx, inst.ID); err != nil {
		return BorrowPreview{}, err
	}
	ids, err := switchAdmission(WithGPUBorrowing(ctx, true), inst, node, instanceSpec{ResourceSpec: *inst.ProvisionedSpec})
	if err != nil {
		return BorrowPreview{}, err
	}
	owners, _, err := gpuSharingRows(global.GVA_DB.WithContext(ctx), node.ID, gpuNow(ctx))
	if err != nil {
		return BorrowPreview{}, err
	}
	owner := uint(value(inst.UserId))
	return countGPUs(owners, owner, ids), nil
}
