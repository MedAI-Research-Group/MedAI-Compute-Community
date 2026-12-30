package instance

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

type gpuChoiceKey struct{}

func WithGPUChoices(ctx context.Context, choices []model.GPUChoice) context.Context {
	return context.WithValue(ctx, gpuChoiceKey{}, choices)
}

func gpuChoices(ctx context.Context) []model.GPUChoice {
	choices, _ := ctx.Value(gpuChoiceKey{}).([]model.GPUChoice)
	return choices
}

func (c GPUCard) choice() model.GPUChoice {
	return model.GPUChoice{Index: c.Index, Key: gpuChoiceID(c.UUID)}
}

func gpuChoiceID(uuid string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(uuid)))
}

func matchesGPUChoices(ids []string, choices []model.GPUChoice) bool {
	if len(choices) == 0 {
		return true
	}
	if len(ids) != len(choices) {
		return false
	}
	for i, id := range ids {
		if gpuChoiceID(id) != choices[i].Key {
			return false
		}
	}
	return true
}

func choicesOverlap(a, b []model.GPUChoice) bool {
	for _, choice := range a {
		if slices.Contains(b, choice) {
			return true
		}
	}
	return false
}

type GPUOption struct {
	model.GPUChoice
	Kind     string `json:"kind"`
	State    string `json:"state"`
	Current  bool   `json:"current,omitempty"`
	Previous bool   `json:"previous,omitempty"`
	External bool   `json:"external,omitempty"`
}

// Use the target instance's pool even when an administrator opens the picker.
// A new instance only needs a node and always belongs to the caller.
func GPUOptions(ctx context.Context, actor uint, admin bool, instanceID, nodeID uint) ([]GPUOption, error) {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	owner := actor
	var inst model.Instance
	if actor == 0 || (instanceID == 0) == (nodeID == 0) {
		return nil, errSwitchChanged
	}
	if instanceID != 0 {
		if db.First(&inst, instanceID).Error != nil || value(inst.UserId) <= 0 || value(inst.NodeId) <= 0 ||
			(!admin && uint(*inst.UserId) != actor) {
			return nil, errSwitchChanged
		}
		owner, nodeID = uint(*inst.UserId), uint(*inst.NodeId)
	}
	var node computenode.ComputeNode
	if db.First(&node, nodeID).Error != nil || !value(node.IsOnShelf) || value(node.DockerAddress) != localDockerAddress {
		return nil, errors.New("节点未开放 GPU")
	}
	nodes, err := remainingResources(ctx, []computenode.ComputeNode{node}, instanceID)
	if err != nil || nodes[int64(nodeID)] == nil || nodes[int64(nodeID)].gpuUnavailable {
		return nil, errors.New("暂时无法核实显卡状态，请稍后刷新")
	}
	r := nodes[int64(nodeID)]
	r.forMember(owner, true)
	options := make([]GPUOption, 0, len(r.cards))
	for _, c := range r.cards {
		if c.State == "ineligible" || c.RequestsPaused {
			continue
		}
		option := GPUOption{GPUChoice: c.choice(), Kind: "public", State: "unavailable"}
		switch r.owners[c.UUID].OwnerID {
		case owner:
			option.Kind = "own"
		case 0:
		default:
			option.Kind = "borrow"
		}
		switch c.State {
		case "available":
			option.State = "available"
		case "allocated", "external":
			option.State = "occupied"
		case "reserved":
			option.State = "reserved"
		}
		option.Current = c.container != "" && c.container == value(inst.ContainerId)
		option.Previous = slices.Contains(inst.GPUDeviceIDs, c.UUID)
		option.External = c.State == "external"
		options = append(options, option)
	}
	return options, nil
}

var errGPUChoice = fmt.Errorf("%w：指定显卡已变化、不可用或无权使用，请刷新后重新选卡", ErrNodeCapacity)

// Call after forMember. A queued request may name a busy device, but actual
// admission always requires the full set to be available at the same time.
func (r *nodeResources) resolveChoices(choices []model.GPUChoice, count int64) ([]string, error) {
	if int64(len(choices)) != count || count <= 0 || len(choices) > len(r.cards) {
		return nil, errors.New("指定显卡数量须与申请张数一致")
	}
	ids := make([]string, 0, len(choices))
	for _, choice := range choices {
		i := slices.IndexFunc(r.cards, func(c GPUCard) bool { return c.Index == choice.Index })
		if i < 0 || r.cards[i].choice() != choice || r.cards[i].State == "ineligible" || slices.Contains(ids, r.cards[i].UUID) {
			return nil, errGPUChoice
		}
		ids = append(ids, r.cards[i].UUID)
	}
	return ids, nil
}

// A request waiting for specific loans must not reserve them against their
// owners while there are public cards it would have to use first.
func (r *nodeResources) respectsPublicPriority(ids []string, owner uint) bool {
	borrowed := r.cost(ids)
	if r.pool(owner) != 0 || borrowed == 0 {
		return true
	}
	public := 0
	for _, card := range r.cards {
		if card.State == "available" && r.owners[card.UUID].OwnerID == 0 {
			public++
		}
	}
	return borrowed <= len(ids)-public
}

func (r *nodeResources) selectedDevices(spec instanceSpec, choices []model.GPUChoice, owner uint) ([]string, error) {
	ids, err := r.resolveChoices(choices, spec.GpuCount)
	if err != nil {
		return nil, err
	}
	if !r.canBind(spec, ids) {
		return nil, errGPUChoice
	}
	if !r.respectsPublicPriority(ids, owner) {
		return nil, errors.New("请优先选择可用的公共卡，缺少的张数可借用贡献卡")
	}
	return ids, nil
}

func (r *nodeResources) admitDevices(ctx context.Context, owner uint, spec instanceSpec, prior []string) ([]string, error) {
	r.forMember(owner, borrowing(ctx))
	if choices := gpuChoices(ctx); choices != nil {
		if err := r.checkCapacity(spec); err != nil {
			return nil, err
		}
		return r.selectedDevices(spec, choices, owner)
	}
	return selectSwitchDevices(r, spec, prior)
}

func (r *nodeResources) canDispatch(spec instanceSpec, q model.GPURequest) bool {
	if r.checkCapacity(spec) != nil {
		return false
	}
	if len(q.GPUChoices) == 0 {
		return true
	}
	_, err := r.selectedDevices(spec, q.GPUChoices, q.OwnerID)
	return err == nil
}
