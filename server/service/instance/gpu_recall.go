package instance

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type GPURecallInput struct {
	Action  string   `json:"action"`
	NodeID  uint     `json:"nodeId"`
	Devices []string `json:"devices"`
	Token   string   `json:"token"`
}

type GPURecallResult struct {
	Token     string         `json:"token"`
	Instances []recallTarget `json:"instances"`
}

type recallTarget struct {
	InstanceID   uint     `json:"instanceId"`
	BorrowerName string   `json:"borrowerName"`
	Devices      []string `json:"devices"`
	Selected     []string `json:"selected"`
	Result       string   `json:"result,omitempty"`

	borrower        uint
	container, boot string
	ownership       []model.GPUOwnership
	allocations     []uint
}

type recallPreview struct {
	GPURecallResult
	node    uint
	devices []string
	expires time.Time
}

// Only the latest preview per contributor is valid. provisionMu protects it.
var recallPreviews = map[uint]recallPreview{}
var errRecall = errors.New("无法核实显卡归属、借用关系或本次运行，请刷新后重新预览")

func RecallGPU(ctx context.Context, actor uint, in GPURecallInput) (GPURecallResult, error) {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	out := GPURecallResult{Instances: []recallTarget{}}
	if actor == 0 || in.NodeID == 0 || len(in.Devices) == 0 {
		return out, errRecall
	}
	db := global.GVA_DB.WithContext(ctx)
	if checkSwitchUser(ctx, actor, system.MedAIMemberAuthority) != nil {
		return out, errRecall
	}
	slices.Sort(in.Devices)
	if len(slices.Compact(in.Devices)) != len(in.Devices) {
		return out, errRecall
	}
	if in.Action == "release" {
		return out, releaseGPUHolds(db, actor, in)
	}
	if in.Action == "confirm" {
		return confirmRecall(ctx, db, actor, in)
	}
	if in.Action != "preview" {
		return out, errRecall
	}
	var active []model.GPUAllocation
	if db.Where("node_id = ? AND released_at IS NULL AND device IN ?", in.NodeID, in.Devices).Order("instance_id, device").Find(&active).Error != nil || len(active) != len(in.Devices) {
		return out, errRecall
	}
	found := make([]string, 0, len(active))
	groups := map[uint][]string{}
	for _, a := range active {
		found = append(found, a.Device)
		groups[a.InstanceID] = append(groups[a.InstanceID], a.Device)
	}
	slices.Sort(found)
	if !slices.Equal(found, in.Devices) {
		return out, errRecall
	}
	for id, selected := range groups {
		target, _, _, err := recallRun(ctx, db, actor, in.NodeID, id, selected)
		if err != nil {
			return GPURecallResult{}, errRecall
		}
		out.Instances = append(out.Instances, target)
	}
	out.Token = uuid.NewString()
	recallPreviews[actor] = recallPreview{out, in.NodeID, in.Devices, db.NowFunc().Add(2 * time.Minute)}
	return out, nil
}

func recallRun(ctx context.Context, db *gorm.DB, actor, nodeID, id uint, selected []string) (recallTarget, model.Instance, *computenode.ComputeNode, error) {
	var inst model.Instance
	t := recallTarget{InstanceID: id, Selected: selected}
	owners, holds, err := gpuSharingRows(db, nodeID, db.NowFunc())
	if err != nil {
		return t, inst, nil, errRecall
	}
	for _, device := range selected {
		if owners[device].OwnerID != actor || holds[device].ID != 0 {
			return t, inst, nil, errRecall
		}
	}
	if db.Where("node_id = ? AND container_status = 'running'", nodeID).First(&inst, id).Error != nil || value(inst.UserId) <= 0 || uint(*inst.UserId) == actor || checkSwitchSettled(ctx, id) != nil {
		return t, inst, nil, errRecall
	}
	t.borrower = uint(*inst.UserId)
	t.container = value(inst.ContainerId)
	t.Devices = inst.GPUDeviceIDs
	var user system.SysUser
	if db.First(&user, t.borrower).Error != nil {
		return t, inst, nil, errRecall
	}
	t.BorrowerName = user.NickName
	if t.BorrowerName == "" {
		t.BorrowerName = user.Username
	}
	var rows []model.GPUAllocation
	// Reject conflicting open intervals, including a second instance claiming the same UUID.
	if db.Where("released_at IS NULL AND (instance_id = ? OR (node_id = ? AND device IN ?))", id, nodeID, t.Devices).Order("id").Find(&rows).Error != nil || len(rows) != len(t.Devices) {
		return t, inst, nil, errRecall
	}
	seen := map[string]bool{}
	for _, a := range rows {
		if seen[a.Device] || a.InstanceID != id || a.Pending || a.OwnerID != t.borrower || a.NodeID != nodeID || !slices.Contains(t.Devices, a.Device) || owners[a.Device].UUID == "" || holds[a.Device].ID != 0 {
			return t, inst, nil, errRecall
		}
		seen[a.Device] = true
		t.allocations = append(t.allocations, a.ID)
		t.ownership = append(t.ownership, owners[a.Device])
	}
	for _, device := range selected {
		if !seen[device] {
			return t, inst, nil, errRecall
		}
	}
	node, err := containerNode(ctx, &inst)
	if err != nil || t.container == "" {
		return t, inst, nil, errRecall
	}
	cli, err := dockerService.CreateDockerClient(node)
	if err != nil {
		return t, inst, nil, errRecall
	}
	defer cli.Close()
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	info, err := cli.Inspect(check, t.container)
	if err != nil || !runningTrainingContainer(info, t.container) || info.HostConfig == nil || !verifiedSwitchDevices(info.HostConfig.DeviceRequests, t.Devices) {
		return t, inst, nil, errRecall
	}
	t.boot = info.State.StartedAt
	return t, inst, node, nil
}
