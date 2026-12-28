package instance

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type GPUSharingInput struct {
	Action string `json:"action"`
	NodeID uint   `json:"nodeId"`
	Cards  []struct {
		UUID    string `json:"uuid"`
		OwnerID *uint  `json:"ownerId"`
	} `json:"cards"`
	Token string `json:"token"`
}

type sharingPreview struct {
	Token     string   `json:"token,omitempty"`
	Conflicts []string `json:"conflicts"`
}

type sharingPlan struct {
	token   string
	expires time.Time
	node    uint
	before  map[string]model.GPUOwnership
	after   map[string]uint
}

// Like switch previews, a plan is single-use and guarded by provisionMu.
var sharingPlans = map[uint]sharingPlan{}
var errSharingChanged = errors.New("显卡、账号或配置已变化，请重新预览")

func ChangeGPUSharing(ctx context.Context, actor uint, in GPUSharingInput) (sharingPreview, error) {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	out := sharingPreview{Conflicts: []string{}}
	if in.NodeID == 0 || actor == 0 || (in.Action != "preview" && in.Action != "confirm") {
		return out, errSharingChanged
	}
	plan := sharingPlans[actor]
	delete(sharingPlans, actor)
	now := gpuNow(ctx)
	if in.Action == "confirm" && (plan.token == "" || plan.token != in.Token || plan.node != in.NodeID || !now.Before(plan.expires)) {
		return out, errSharingChanged
	}
	db := global.GVA_DB.WithContext(ctx)
	var admin system.SysUser
	if db.First(&admin, actor).Error != nil || !admin.ComputeAccessEnabled() || admin.AuthorityId != system.MedAIAdminAuthority {
		return out, errSharingChanged
	}
	nodes, err := gpuInventoryLocked(queueContext(ctx, 0, true))
	if err != nil {
		return out, errGPUControl
	}
	var target *GPUNode
	for i := range nodes {
		if nodes[i].ID == in.NodeID {
			target = &nodes[i]
		}
	}
	if target == nil || target.Count == 0 || int(target.Count) != len(target.Cards) || len(in.Cards) != len(target.Cards) {
		return out, errSharingChanged
	}
	if target.Reason != "" {
		return out, errGPUControl
	}
	owners, holds, err := gpuSharingRows(db, in.NodeID, now)
	if err != nil {
		return out, errGPUControl
	}
	after := make(map[string]uint, len(in.Cards))
	accounts, err := sharingAccounts(db)
	if err != nil {
		return out, errGPUControl
	}
	eligible := map[uint]bool{0: true}
	for _, account := range accounts {
		eligible[account.ID] = true
	}
	for _, c := range in.Cards {
		if c.OwnerID == nil || !eligible[*c.OwnerID] {
			return out, errSharingChanged
		}
		after[c.UUID] = *c.OwnerID
	}
	if in.Action == "confirm" && (!maps.Equal(after, plan.after) || !maps.Equal(owners, plan.before)) {
		return out, errSharingChanged
	}
	current := sharingPlan{node: in.NodeID, before: owners, after: after}
	if err := current.checkConflicts(db, target, holds, now, &out); err != nil {
		return out, err
	}
	if len(out.Conflicts) > 0 {
		if in.Action == "confirm" {
			return out, errSharingChanged
		}
		return out, nil
	}
	if in.Action == "preview" {
		out.Token = uuid.NewString()
		current.token, current.expires = out.Token, now.Add(time.Minute)
		sharingPlans[actor] = current
		return out, nil
	}
	err = current.apply(db, actor)
	if err != nil {
		return out, errGPUControl
	}
	return out, nil
}

func (p sharingPlan) checkConflicts(db *gorm.DB, target *GPUNode, holds map[string]model.GPURecall, now time.Time, out *sharingPreview) error {
	contributors := make(map[uint]bool)
	for _, owner := range p.after {
		if owner != 0 {
			contributors[owner] = true
		}
	}
	var handoffs []model.SwitchHandoff
	if err := db.Where("node_id = ?", p.node).Find(&handoffs).Error; err != nil {
		return errGPUControl
	}
	for _, h := range handoffs {
		out.Conflicts = append(out.Conflicts, fmt.Sprintf("实例 #%d 交接尚未完成，请先核实", h.InstanceID))
	}
	for _, c := range target.Cards {
		owner, ok := p.after[c.UUID]
		if !ok {
			return errSharingChanged
		}
		if p.before[c.UUID].OwnerID == owner {
			continue
		}
		if _, held := holds[c.UUID]; held || c.instanceID != 0 || c.container != "" || c.State == "external" || c.State == "reserved" || c.State == "checking" {
			out.Conflicts = append(out.Conflicts, fmt.Sprintf("GPU %d 正在使用、核验或已预留，请先归还", c.Index))
		}
	}
	var active []model.GPUAllocation
	if db.Where("node_id = ? AND released_at IS NULL", p.node).Find(&active).Error != nil {
		return errGPUControl
	}
	for _, a := range active {
		owner, ok := p.after[a.Device]
		if !ok || a.Pending || p.before[a.Device].OwnerID != owner || contributors[a.OwnerID] && owner != a.OwnerID {
			out.Conflicts = append(out.Conflicts, fmt.Sprintf("实例 #%d 的显卡分配与新配置冲突，请核实并归还", a.InstanceID))
		}
	}
	var requests []model.GPURequest
	if db.Where("node_id = ? AND status IN ?", p.node, []string{"booked", "held", "starting"}).Find(&requests).Error != nil {
		return errGPUControl
	}
	// Inspect inventory before fungible bookings are withheld. Reapply each
	// overlapping peak to the pool the member would use after this change.
	proposed := nodeResources{owners: make(map[string]model.GPUOwnership)}
	slots := map[uint]int64{}
	for _, c := range target.Cards {
		owner := p.after[c.UUID]
		proposed.owners[c.UUID] = model.GPUOwnership{OwnerID: owner}
		if c.State == "available" {
			slots[owner]++
		}
	}
	for pool, group := range proposed.bookings(requests, p.node) {
		if bookingPeak(group, p.node, now, nil) > slots[pool] {
			for _, r := range group {
				out.Conflicts = append(out.Conflicts, fmt.Sprintf("预约 #%d 所在分组的可用显卡不足，请先处理", r.ID))
			}
		}
	}
	for _, r := range requests {
		if r.Status != "booked" {
			out.Conflicts = append(out.Conflicts, fmt.Sprintf("请求 #%d 已保留或正在开机，请先处理", r.ID))
			continue
		}
		for _, choice := range r.GPUChoices {
			card := slices.IndexFunc(target.Cards, func(c GPUCard) bool { return c.choice() == choice })
			if card < 0 || p.after[target.Cards[card].UUID] != proposed.pool(r.OwnerID) {
				out.Conflicts = append(out.Conflicts, fmt.Sprintf("预约 #%d 指定的 GPU %d 与新归属冲突", r.ID, choice.Index))
			}
		}
	}
	for id, h := range switchPreviews {
		if h.Node == int64(p.node) && h.Target.GpuCount > 0 {
			out.Conflicts = append(out.Conflicts, fmt.Sprintf("实例 #%d 正在确认换卡", id))
		}
	}
	for id := range holds {
		if _, ok := p.after[id]; !ok {
			out.Conflicts = append(out.Conflicts, "存在离线显卡的收回或预留记录，请先核对")
		}
	}

	return nil
}

func (p sharingPlan) apply(db *gorm.DB, actor uint) error {
	return db.Transaction(func(tx *gorm.DB) error {
		for id, prev := range p.before {
			if _, exists := p.after[id]; exists {
				continue
			}
			if err := tx.Delete(&prev).Error; err != nil {
				return err
			}
			if err := recordGPUSharing(tx, actor, p.node, id, 0, "remove", fmt.Sprintf("原归属 %d", prev.OwnerID)); err != nil {
				return err
			}
		}
		for id, owner := range p.after {
			prev, ok := p.before[id]
			if ok && prev.OwnerID == owner {
				continue
			}
			row := model.GPUOwnership{NodeID: p.node, UUID: id, OwnerID: owner, Version: prev.Version + 1}
			if err := tx.Save(&row).Error; err != nil {
				return err
			}
			if err := recordGPUSharing(tx, actor, p.node, id, 0, "assign", fmt.Sprintf("归属 %d → %d", prev.OwnerID, owner)); err != nil {
				return err
			}
		}
		return nil
	})
}
