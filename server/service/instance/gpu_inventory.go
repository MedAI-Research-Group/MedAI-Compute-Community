package instance

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpuguard"
	"github.com/moby/moby/client"
)

type GPUNode struct {
	ID        uint      `json:"id"`
	Name      string    `json:"name"`
	Count     int64     `json:"count"`
	Available int64     `json:"available"`
	Reason    string    `json:"reason"`
	Cards     []GPUCard `json:"cards"`
}

func GPUInventory(ctx context.Context) ([]GPUNode, error) {
	return gpuInventoryFor(ctx, 0)
}
func gpuInventoryFor(ctx context.Context, owner uint) ([]GPUNode, error) {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	return gpuInventoryForLocked(ctx, owner)
}

func gpuInventoryLocked(ctx context.Context) ([]GPUNode, error) {
	return gpuInventoryForLocked(ctx, 0)
}
func gpuInventoryForLocked(ctx context.Context, owner uint) ([]GPUNode, error) {
	var nodes []computenode.ComputeNode
	if err := global.GVA_DB.WithContext(ctx).Where("docker_address = ?", localDockerAddress).Find(&nodes).Error; err != nil {
		return nil, err
	}
	resources, err := remainingResources(ctx, nodes, 0)
	if err != nil {
		return nil, err
	}
	out := make([]GPUNode, 0, len(nodes))
	now := gpuNow(ctx)
	enabled := GPUChecksEnabled()
	for _, node := range nodes {
		r := resources[int64(node.ID)]
		if owner != 0 {
			r.forMember(owner, borrowing(ctx))
		} else {
			for i := range r.cards {
				if r.cards[i].State == "held" {
					r.cards[i].State = "reserved"
				}
			}
		}
		if enabled {
			for i := range r.cards {
				r.cards[i].NextCheckAt = nextGPUCheck(&r.cards[i], now)
			}
		}
		if !value(node.IsOnShelf) {
			r.freeze("节点已下架")
		}
		if r.gpuUnavailable {
			for i := range r.cards {
				card := &r.cards[i]
				if card.State == "available" {
					card.State, card.Reason = "unknown", r.reason
				}
			}
		}
		out = append(out, GPUNode{node.ID, value(node.Name), r.gpuCount, r.gpuSlots(instanceSpec{}), r.reason, r.cards})
	}
	return out, nil
}

func (r *nodeResources) probeGPUs(ctx context.Context, excludeCID string) {
	if guard := gpuguard.Read(false); guard != nil && guard.State != "healthy" {
		r.freeze("GPU 暂停分配：" + guard.Reason)
		return
	}
	sample, at, err := gpuFileSnapshot(os.Getenv("MEDAI_GPU_INVENTORY_FILE"), 20*time.Second)
	if err != nil {
		r.freeze("未收到有效 GPU 身份采样，请检查宿主机采集器")
		return
	}
	r.inventoryAt = at
	r.cards, err = parseGPUCards(sample)
	if err != nil {
		r.freeze(err.Error())
		return
	}
	if int64(len(r.cards)) != r.gpuCount {
		r.freeze("采样卡数与节点配置不符")
	}
	for i := range r.cards {
		c := &r.cards[i]
		if !strings.EqualFold(strings.TrimPrefix(c.Name, "NVIDIA "), strings.TrimPrefix(strings.TrimSpace(value(r.node.GpuName)), "NVIDIA ")) || (int64(c.TotalMiB)+1023)/1024 < r.perCardMemory {
			c.State, c.Reason = "unknown", "型号或显存与节点配置不符"
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cli, err := localDiskClient()
	if err != nil {
		r.freeze("无法连接专用引擎")
		return
	}
	defer cli.Close()
	systemInfo, err := cli.Info(ctx, client.InfoOptions{})
	info := systemInfo.Info
	if err != nil {
		r.freeze("专用引擎失联")
		return
	}
	if info.DefaultRuntime != "runc" {
		r.freeze("专用引擎默认运行时不是 runc")
		return
	}
	if _, ok := info.Runtimes["nvidia"]; !ok {
		r.freeze("专用引擎未注册 NVIDIA 运行时")
		return
	}
	active, err := cli.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		r.freeze("无法读取引擎占用")
		return
	}
	for _, item := range active.Items {
		inspect, err := cli.Inspect(ctx, item.ID)
		if err != nil || item.ID == "" || inspect.ID != item.ID || inspect.HostConfig == nil {
			r.freeze("无法确认活动容器设备")
			return
		}
		host := inspect.HostConfig
		if host.Privileged || len(host.Devices) > 0 || len(host.DeviceCgroupRules) > 0 || host.Runtime != "" && host.Runtime != "runc" {
			r.freeze("存在无法核实设备权限的容器")
			return
		}
		for _, req := range host.DeviceRequests {
			if req.Driver != "nvidia" || req.Count != 0 || len(req.DeviceIDs) == 0 {
				r.freeze("存在非 UUID 设备授权")
				return
			}
			for _, id := range req.DeviceIDs {
				card := r.card(id)
				if card == nil || card.container != "" {
					r.freeze("引擎设备归属不明")
					return
				}
				card.container = item.ID
				if item.ID == excludeCID && card.State == "external" {
					card.State, card.Reason = "available", "当前实例原卡"
				}
				if item.ID != excludeCID && card.State == "available" {
					card.State, card.Reason = "external", "引擎已有设备授权"
				}
			}
		}
	}
	// Apply eligibility last so crediting the old binding during a switch
	// cannot turn an expired card back into an available one.
	path := os.Getenv("MEDAI_GPU_PROOF_FILE")
	var current GPUEnvironment
	metadata, err := gpuFile(path+".environment", 24*time.Hour)
	if path == "" || err != nil || json.Unmarshal([]byte(metadata), &current) != nil || current.EngineID != info.ID || current.NodeID != r.node.ID {
		r.freeze("无法核实节点、专用引擎代次或验证环境")
		return
	}
	policy := os.Getenv("MEDAI_GPU_VERIFIER_POLICY")
	if current.Policy == "single-v1" || (policy != "" && policy != current.Policy) ||
		(current.Policy == "single-v2" && !liveGPUGeneration(ctx, current.Generation)) {
		r.freeze("验证策略或专用引擎启动代次不符，请重新核验")
		return
	}
	r.environment = current
	proof, err := gpuFile(path, 24*time.Hour)
	if err != nil {
		r.freeze("缺少有效节点隔离证明")
		return
	}
	if err := QualifyGPUCards(r.cards, proof, current, gpuNow(ctx)); err != nil {
		r.freeze(err.Error())
	}
}

type gpuCapacity struct {
	Available int64    `json:"available"`
	Paused    bool     `json:"paused"`
	States    []string `json:"states"`
}

// Only publish fixed categories. Node, proof, UUID and owner details stay private.
func memberGPUCapacity(nodes []GPUNode) *gpuCapacity {
	labels := map[string]string{
		"allocated": "占用中", "external": "占用中", "reserved": "已预留", "paused": "已暂停申请",
		"unhealthy": "异常", "unknown": "状态待核", "checking": "复验中",
		"unverified": "待验证", "expired": "已过期", "failed": "复验失败", "isolated": "已隔离",
	}
	var out *gpuCapacity
	for _, n := range nodes {
		if n.Count == 0 {
			continue
		}
		if n.Reason != "" || out != nil {
			return &gpuCapacity{Paused: true}
		}
		out = &gpuCapacity{Available: n.Available, States: []string{}}
		seen := map[string]bool{}
		for _, c := range n.Cards {
			label := labels[c.State]
			if label != "" && !seen[label] {
				out.States = append(out.States, label)
				seen[label] = true
			}
		}
	}
	return out
}
