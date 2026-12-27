package instance

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/flipped-aurora/gin-vue-admin/server/service/networkpolicy"
	"github.com/moby/moby/client"
)

// NetworkIsolationEnabled preserves existing administrator-only nodes during migration.
// A configured but empty socket is a failed deployment and must block launches.
func NetworkIsolationEnabled() bool { _, set := os.LookupEnv("MEDAI_NETWORK_SOCKET"); return set }

// CheckNetworkIsolation is mandatory for self-service admission, even when
// legacy administrators have not yet opted the node into the isolated bridge.
// Pass an empty ID before creation, or the actual ID before start/restart/exec.
func CheckNetworkIsolation(ctx context.Context, cli *engine.Client, id string) (string, error) {
	if cli == nil || cli.DaemonHost() != engineEndpoint() {
		return "", errors.New("网络隔离仅支持本机 Docker 节点")
	}
	state, err := networkpolicy.Query(ctx, http.MethodGet, networkpolicy.Change{})
	if err != nil {
		return "", err
	}
	if !state.Ready || state.DNS == "" {
		return "", errors.New("网络隔离策略未就绪，请管理员核对规则")
	}
	result, err := cli.NetworkInspect(ctx, networkpolicy.Network, client.NetworkInspectOptions{})
	n := result.Network
	if err != nil || n.ID == "" || n.Name != networkpolicy.Network || n.Driver != "bridge" || n.EnableIPv6 || n.Internal || len(n.IPAM.Config) != 1 || n.IPAM.Config[0].Subnet.String() != networkpolicy.Subnet ||
		n.Options["com.docker.network.bridge.name"] != networkpolicy.Bridge || n.Options["com.docker.network.bridge.enable_icc"] != "false" {
		return "", errors.New("隔离网桥缺失或配置不符，请管理员核对")
	}
	if id != "" {
		c, err := cli.Inspect(ctx, id)
		if err != nil || c.HostConfig == nil || c.NetworkSettings == nil || len(c.NetworkSettings.Networks) != 1 {
			return "", errors.New("无法核对实例网络")
		}
		endpoint := c.NetworkSettings.Networks[networkpolicy.Network]
		h := c.HostConfig
		// Docker populates the endpoint ID on attachment. A newly created or
		// stopped container can have only the network name until the next start.
		detached := c.State != nil && (c.State.Status == "created" || c.State.Status == "exited")
		if endpoint == nil || (endpoint.NetworkID != n.ID && !(detached && endpoint.NetworkID == "")) ||
			string(h.NetworkMode) != networkpolicy.Network ||
			h.Privileged || len(h.CapAdd) > 0 || !slices.Contains(h.CapDrop, "ALL") || len(h.DNS) != 1 || h.DNS[0].String() != state.DNS ||
			len(h.PortBindings) > 0 || h.PublishAllPorts || !h.RestartPolicy.IsNone() || !slices.Contains(h.SecurityOpt, "no-new-privileges=true") {
			return "", errors.New("实例未满足隔离策略，请管理员迁移后再试")
		}
		for _, m := range c.Mounts {
			if m.Type != "bind" {
				continue
			}
			src := filepath.Clean(m.Source)
			library := strings.HasPrefix(m.Destination, "/datasets/") || strings.HasPrefix(m.Destination, "/models/")
			if (m.Destination != "/data" && (m.RW || !library)) ||
				src == "/" || src == "/var" || src == "/run" || src == "/var/run" || strings.HasPrefix(src, "/run/") || strings.HasPrefix(src, "/var/run/") || strings.HasSuffix(src, ".sock") {
				return "", errors.New("隔离实例不允许挂载管理接口或未授权路径")
			}
		}
	}
	return state.DNS, nil
}
