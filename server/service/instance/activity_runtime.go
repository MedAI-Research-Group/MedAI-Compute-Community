package instance

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/moby/moby/client"
)

var sshHelpers sync.Map

// TrackSSHHelper identifies the jumpbox's own relay and bootstrap execs.
// The sampler revalidates the PID and container with Docker on every pass.
func TrackSSHHelper(exec string, relay bool) func() {
	sshHelpers.Store(exec, relay)
	return func() { sshHelpers.Delete(exec) }
}

// SampleActivity returns partial observations on error. Recognize only a verified
// keepalive and known resident editor processes. Never retain process arguments.
func SampleActivity(ctx context.Context, node *computenode.ComputeNode, id string, gpus int64, stats *ContainerStats) model.ActivitySample {
	return sampleActivity(ctx, node, id, gpus, stats, nil)
}

func sampleActivity(ctx context.Context, node *computenode.ComputeNode, id string, gpus int64, stats *ContainerStats, manual *switchProcesses) model.ActivitySample {
	s := model.ActivitySample{At: time.Now(), GPUState: "missing"}
	if gpus == 0 {
		s.GPUState = "none"
	}
	if stats == nil {
		return s
	}
	if gpus > 0 && stats.GPUDevices == gpus && stats.GPUUtilization != nil && stats.GPUMemorySizeGB > 0 {
		s.GPUState = "available"
		s.GPU = stats.GPUUtilization
		s.GPUMemory = &stats.GPUMemoryUsageRate
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cli, err := dockerService.CreateDockerClient(node)
	if err != nil {
		return s
	}
	defer cli.Close()
	info, err := cli.Inspect(ctx, id)
	if err != nil || info.ID != id || info.State == nil || !info.State.Running || info.State.Status != "running" || info.State.Paused || info.State.Restarting || info.State.Pid <= 0 {
		return s
	}
	s.Run = info.State.StartedAt
	top, err := cli.ContainerTop(ctx, id, client.ContainerTopOptions{Arguments: []string{"-eo", "pid,ppid,comm"}})
	if err == nil && len(top.Processes) > 0 {
		cmd := path.Base(info.Path)
		keepalive := (cmd == "sleep" && slices.Equal(info.Args, []string{"infinity"})) || (cmd == "tail" && slices.Equal(info.Args, []string{"-f", "/dev/null"}))
		init := info.HostConfig != nil && value(info.HostConfig.Init)
		busy := !keepalive || !onlyKeepalive(top.Processes, strconv.Itoa(info.State.Pid), cmd, init)
		if busy && keepalive {
			columns := "pid,ppid,comm,args"
			if manual != nil {
				columns = "pid,ppid,stat,comm,args"
			}
			detail, topErr := cli.ContainerTop(ctx, id, client.ContainerTopOptions{Arguments: []string{"-eo", columns}})
			helpers := map[string]bool{}
			labs := map[string]bool{}
			for _, execID := range info.ExecIDs {
				if raw, ok := labProcesses.Load(execID); ok {
					proc := raw.(*labProcess)
					state, err := cli.ExecInspect(ctx, execID, client.ExecInspectOptions{})
					if err == nil && state.Running && state.ContainerID == id && state.ID == execID && state.PID > 0 && proc.activity.Idle(ctx, proc.idle) {
						labs[strconv.Itoa(state.PID)] = true
					}
				}
				if relay, ok := sshHelpers.Load(execID); ok {
					state, err := cli.ExecInspect(ctx, execID, client.ExecInspectOptions{})
					if err == nil && state.Running && state.ContainerID == id && state.ID == execID && state.PID > 0 {
						helpers[strconv.Itoa(state.PID)] = relay.(bool)
					}
				}
			}
			if manual != nil && topErr == nil {
				if !manual.inspect(top.Processes, detail.Processes, strconv.Itoa(info.State.Pid), cmd, init, helpers, labs) {
					return s
				}
				busy = len(manual.blockers) > 0
			} else if topErr == nil && len(detail.Processes) == len(top.Processes) && residentTools(detail.Processes, strconv.Itoa(info.State.Pid), cmd, init, helpers, labs) {
				s.Editor = true
				busy = false
			}
		}
		s.Tasks = &busy
	}
	stream, err := cli.ContainerStats(ctx, id, client.ContainerStatsOptions{})
	if err != nil {
		return s
	}
	defer stream.Body.Close()
	var counters struct {
		CPU struct {
			Usage struct {
				Total *uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
		} `json:"cpu_stats"`
		Block struct {
			Entries []struct {
				Op    string
				Value uint64
			} `json:"io_service_bytes_recursive"`
		} `json:"blkio_stats"`
	}
	if json.NewDecoder(stream.Body).Decode(&counters) != nil {
		return s
	}
	if counters.CPU.Usage.Total != nil {
		s.CPUTime = counters.CPU.Usage.Total
		s.CPU = &stats.CPUUsagePercentRaw
	}
	if counters.Block.Entries != nil {
		var sum uint64
		for _, e := range counters.Block.Entries {
			if strings.EqualFold(e.Op, "read") || strings.EqualFold(e.Op, "write") {
				sum += e.Value
			}
		}
		s.IO = &sum
	} else if cli.DaemonHost() == engineEndpoint() && emptyIOCounters(info.State.Pid, info.ID) {
		// Docker serializes an untouched cgroup v2 io.stat as null.
		s.IO = new(uint64)
	}
	return s
}

func emptyIOCounters(pid int, id string) bool {
	if _, err := hex.DecodeString(id); err != nil || len(id) != 64 {
		return false
	}
	group, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		return false
	}
	dir, ok := strings.CutPrefix(strings.TrimSpace(string(group)), "0::")
	if !ok || !path.IsAbs(dir) || path.Clean(dir) != dir ||
		(path.Base(dir) != id && path.Base(dir) != "docker-"+id+".scope") {
		return false
	}
	data, err := os.ReadFile(path.Join("/sys/fs/cgroup", dir, "io.stat"))
	return err == nil && len(data) == 0
}
