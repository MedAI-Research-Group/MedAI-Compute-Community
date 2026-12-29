package instance

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"go.uber.org/zap"
)

type hostCommand struct {
	Action    string
	Account   string
	Devices   []string
	Container string
	Before    int64
	Samples   map[string]string
}

type hostReply struct {
	OK    bool
	Holds []model.HostGPUHold
}

// Only the privileged helper can enter the service's private data directory.
// This endpoint is not mounted on the web router.
func RunHostGPUService(ctx context.Context) {
	path := os.Getenv("MEDAI_HOST_GPU_SOCKET")
	if path == "" {
		return
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		if c, e := net.DialTimeout("unix", path, time.Second); e == nil {
			c.Close()
			return
		}
		if err = os.Remove(path); err != nil {
			return
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		global.GVA_LOG.Error("创建宿主机 GPU 控制接口失败", zap.Error(err))
		return
	}
	defer l.Close()
	if err = os.Chmod(path, 0600); err != nil {
		return
	}
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		handleHostGPU(ctx, c)
	}
}

func handleHostGPU(ctx context.Context, c net.Conn) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	var in hostCommand
	if json.NewDecoder(io.LimitReader(c, 8192)).Decode(&in) != nil {
		return
	}
	out, err := hostOperation(ctx, in)
	if err != nil {
		global.GVA_LOG.Warn("宿主机 GPU 预留操作未完成", zap.Error(err))
	}
	_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_ = json.NewEncoder(c).Encode(hostReply{OK: err == nil, Holds: out})
}

func hostOperation(ctx context.Context, in hostCommand) ([]model.HostGPUHold, error) {
	db := global.GVA_DB.WithContext(ctx)
	list := func() ([]model.HostGPUHold, error) {
		var holds []model.HostGPUHold
		err := db.Find(&holds).Error
		return holds, err
	}
	if in.Action == "status" {
		return list()
	}
	if (in.Action == "claim" || in.Action == "release") && in.Account != "scj" && in.Account != "ddf" {
		return nil, invalidGPU
	}
	provisionMu.Lock()
	defer provisionMu.Unlock()
	now := time.Now().UTC()
	for _, id := range in.Devices {
		if !gpuUUID.MatchString(id) {
			return nil, invalidGPU
		}
	}
	switch in.Action {
	case "claim":
		if len(in.Devices) == 0 || len(in.Devices) > 5 || in.Before <= 0 || now.Sub(time.UnixMilli(in.Before)) > 5*time.Minute || in.Before > now.UnixMilli() {
			return nil, invalidGPU
		}
		if err := startHostClaim(ctx, db, in); err != nil {
			return nil, err
		}
	case "release":
		if len(in.Devices) != 1 {
			return nil, invalidGPU
		}
		var h model.HostGPUHold
		if err := db.Where("uuid = ? AND account = ?", in.Devices[0], in.Account).First(&h).Error; err != nil {
			return nil, err
		}
		if err := endHostHold(db, h, "host_release"); err != nil {
			return nil, err
		}
	case "sample":
		sampled := time.UnixMilli(in.Before).UTC()
		if now.Before(sampled) || now.Sub(sampled) > 20*time.Second {
			return nil, invalidGPU
		}
		holds, err := list()
		if err != nil {
			return nil, err
		}
		for _, h := range holds {
			sample := in.Samples[h.UUID]
			switch sample {
			case "active:scj", "active:ddf", "active":
				if sample == "active:"+h.Account {
					sample = "active"
				} else {
					sample = "busy"
				}
			}
			if sample == "" || sampled.Before(h.CreatedAt) {
				continue
			}
			if h.Phase == "pending" {
				if err := reviewHostClaim(ctx, db, h, sample); err != nil {
					return nil, err
				}
				continue
			}
			prev := h.Phase
			if observeHostHold(&h, sampled, sample) {
				if err := endHostHold(db, h, "host_expired"); err != nil {
					return nil, err
				}
			} else if err := db.Save(&h).Error; err != nil {
				return nil, err
			}
			if prev != h.Phase {
				requestDashboardUpdate()
			}
		}
	default:
		return nil, invalidGPU
	}
	return list()
}
