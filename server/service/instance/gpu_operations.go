package instance

import (
	"context"
	"errors"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
)

type GPUOperation struct {
	returned   bool
	NodeID     uint   `json:"nodeId"`
	UUID       string `json:"uuid"`
	ControlKey string `json:"controlKey,omitempty"`
	Action     string `json:"action"`
	Reason     string `json:"reason"`
	Confirm    bool   `json:"confirm"`
}

var errGPUControl = errors.New("无法核对设备或保存操作，请刷新后重试")

// Caller holds provisionMu. Read through the same reservations as admission.
func gpuTarget(ctx context.Context, in GPUOperation) (*nodeResources, *GPUCard, error) {
	var node computenode.ComputeNode
	if global.GVA_DB.WithContext(ctx).Where("docker_address = ?", localDockerAddress).First(&node, in.NodeID).Error != nil {
		return nil, nil, errGPUControl
	}
	free, err := remainingResources(ctx, []computenode.ComputeNode{node}, 0)
	if err != nil {
		return nil, nil, errGPUControl
	}
	r := free[int64(in.NodeID)]
	if in.ControlKey != "" {
		for i := range r.cards {
			if gpuChoiceID(r.cards[i].UUID) == in.ControlKey {
				return r, &r.cards[i], nil
			}
		}
		return nil, nil, errGPUControl
	}
	c := r.card(in.UUID)
	if c == nil {
		return nil, nil, errGPUControl
	}
	return r, c, nil
}

func saveControl(db *gorm.DB, control *model.GPUControl, event model.GPUControlEvent) error {
	if db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(control).Error; err != nil {
			return err
		}
		return tx.Create(&event).Error
	}) != nil {
		return errGPUControl
	}
	requestDashboardUpdate()
	return nil
}

func (in GPUOperation) validTarget() bool {
	if in.ControlKey == "" {
		return gpuUUID.MatchString(in.UUID)
	}
	return in.UUID == "" && len(in.ControlKey) == 64 &&
		(in.Action == "pause" || in.Action == "resume" || in.Action == "verify")
}

func ChangeGPU(ctx context.Context, actor uint, in GPUOperation) error {
	in.Reason = strings.TrimSpace(in.Reason)
	if actor == 0 || in.NodeID == 0 || !in.validTarget() || in.Reason == "" || len(in.Reason) > 600 {
		return errors.New("请核对节点、完整设备标识并填写操作原因")
	}
	if in.Action == "verify" {
		return ReverifyGPU(ctx, actor, in)
	}
	provisionMu.Lock()
	defer provisionMu.Unlock()
	r, c, err := gpuTarget(ctx, in)
	if err != nil {
		return err
	}
	db := global.GVA_DB.WithContext(ctx)
	in.UUID = c.UUID
	control := model.GPUControl{NodeID: in.NodeID, UUID: strings.ToLower(in.UUID)}
	if db.Where("node_id = ? AND uuid = ?", control.NodeID, control.UUID).Limit(1).Find(&control).Error != nil {
		return errGPUControl
	}
	event := model.GPUControlEvent{Actor: actor, NodeID: in.NodeID, UUID: in.UUID, Reason: in.Reason, Action: in.Action, Result: "success", Attempt: control.Attempt}
	switch in.Action {
	case "pause", "resume":
		control.RequestsPaused = in.Action == "pause"
	case "isolate":
		control.Isolated, control.Reason, control.VerifiedAttempt = true, in.Reason, ""
	case "release":
		if !in.Confirm || !c.CanRelease || r.gpuUnavailable || c.State != "isolated" {
			return errors.New("请先完成隔离后的有效复验，核对空闲状态并确认解除")
		}
		control.Isolated, control.Reason = false, ""
	default:
		return errGPUControl
	}
	return saveControl(db, &control, event)
}
