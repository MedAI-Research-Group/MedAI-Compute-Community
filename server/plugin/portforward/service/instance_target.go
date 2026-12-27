package service

import (
	"context"
	"fmt"
	"net"

	"github.com/docker/docker/client"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/plugin/portforward/model"
)

// InstanceTargetIP resolves the current bridge address of the authorized local container.
func InstanceTargetIP(ctx context.Context, rule *model.PortForward) (string, error) {
	if rule.InstanceID == 0 {
		return "", fmt.Errorf("instance is required")
	}
	var instanceRow instance.Instance
	query := global.GVA_DB.WithContext(ctx).Where("id = ?", rule.InstanceID)
	if rule.OwnerID != 0 {
		query = query.Where("user_id = ?", rule.OwnerID)
	}
	if err := query.First(&instanceRow).Error; err != nil || instanceRow.ContainerId == nil || instanceRow.NodeId == nil {
		return "", fmt.Errorf("instance is unavailable")
	}
	if !instanceRow.CanReadContainer(rule.OwnerID, rule.OwnerID == 0) {
		return "", fmt.Errorf("instance is unavailable")
	}
	const socket = "unix:///var/run/docker.sock"
	var node computenode.ComputeNode
	if err := global.GVA_DB.WithContext(ctx).First(&node, *instanceRow.NodeId).Error; err != nil ||
		node.DockerAddress == nil || *node.DockerAddress != socket {
		return "", fmt.Errorf("instance is not on the local node")
	}
	cli, err := client.NewClientWithOpts(client.WithHost(socket), client.WithAPIVersionNegotiation())
	if err != nil {
		return "", err
	}
	defer cli.Close()
	current, err := cli.ContainerInspect(ctx, *instanceRow.ContainerId)
	if err != nil || current.State == nil || !current.State.Running || current.Config == nil ||
		current.Config.Labels["managed-by"] != "medai-tianqi" || current.NetworkSettings == nil {
		return "", fmt.Errorf("instance container is unavailable")
	}
	network := current.NetworkSettings.Networks["medai-tianqi"]
	if network == nil || net.ParseIP(network.IPAddress) == nil {
		return "", fmt.Errorf("instance has no bridge address")
	}
	return network.IPAddress, nil
}
