package hostmetrics

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"go.uber.org/zap"
)

const interval = 5 * time.Second
const historySize = 120
const minuteInterval = time.Minute

type NetworkRates struct {
	RxBytesPerSec float64 `json:"rxBytesPerSec"`
	TxBytesPerSec float64 `json:"txBytesPerSec"`
}

type NetworkStats struct {
	NetworkRates
	TotalRxBytes uint64 `json:"totalRxBytes"`
	TotalTxBytes uint64 `json:"totalTxBytes"`
}

type NetworkPoint struct {
	Timestamp time.Time `json:"timestamp"`
	NetworkRates
	ByInterface map[string]NetworkRates `json:"byInterface"`
}

type Network struct {
	All         NetworkStats            `json:"all"`
	Interfaces  []string                `json:"interfaces"`
	ByInterface map[string]NetworkStats `json:"byInterface"`
	History     []NetworkPoint          `json:"history"`
}

type DiskRates struct {
	ReadBytesPerSec  float64 `json:"readBytesPerSec"`
	WriteBytesPerSec float64 `json:"writeBytesPerSec"`
}

type DiskPoint struct {
	Timestamp time.Time `json:"timestamp"`
	DiskRates
}

type DiskIO struct {
	DiskRates
	TotalReadBytes  uint64      `json:"totalReadBytes"`
	TotalWriteBytes uint64      `json:"totalWriteBytes"`
	History         []DiskPoint `json:"history"`
}

type Snapshot struct {
	SampledAt time.Time `json:"sampledAt"`
	Host      Host      `json:"host"`
	Load      Load      `json:"load"`
	CPU       CPU       `json:"cpu"`
	Memory    Memory    `json:"memory"`
	Disks     []Disk    `json:"disks"`
	Network   Network   `json:"network"`
	DiskIO    DiskIO    `json:"diskIo"`
	GPUs      []GPU     `json:"gpus"`
}

type MonitorPoint struct {
	Timestamp time.Time    `json:"timestamp"`
	CPU       CPU          `json:"cpu"`
	Memory    Memory       `json:"memory"`
	Load      Load         `json:"load"`
	Network   NetworkPoint `json:"network"`
	DiskIO    DiskRates    `json:"diskIo"`
	GPUs      []GPU        `json:"gpus"`
}

type MonitorHistory struct {
	Range           string         `json:"range"`
	IntervalSeconds int            `json:"intervalSeconds"`
	Points          []MonitorPoint `json:"points"`
}

type historyRing struct {
	points     []MonitorPoint
	next, size int
}

func (h *historyRing) add(point MonitorPoint) {
	h.points[h.next] = point
	h.next = (h.next + 1) % len(h.points)
	h.size = min(h.size+1, len(h.points))
}

func (h *historyRing) at(index int) MonitorPoint {
	return h.points[(h.next+len(h.points)-h.size+index)%len(h.points)]
}

var collector = struct {
	sync.RWMutex
	latest          Snapshot
	recent, minutes historyRing
	lastMinute      sample
	processes       []Process
}{
	recent:  historyRing{points: make([]MonitorPoint, 180)},
	minutes: historyRing{points: make([]MonitorPoint, 1440)},
}

func Start(ctx context.Context, hostIP string, log *zap.Logger) error {
	previous, err := readSample()
	if err != nil {
		return err
	}
	select {
	case <-time.After(350 * time.Millisecond):
	case <-ctx.Done():
		return ctx.Err()
	}
	current, err := readSample()
	if err != nil {
		return err
	}
	host, err := readHost(hostIP, current.boot)
	if err != nil {
		return err
	}
	record(ctx, host, previous, current)

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		previous := current
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				current, err := readSample()
				if err != nil {
					log.Warn("主机指标采集失败", zap.Error(err))
					continue
				}
				record(ctx, host, previous, current)
				previous = current
			}
		}
	}()
	return nil
}

func Latest() Snapshot {
	collector.RLock()
	defer collector.RUnlock()
	snapshot := collector.latest
	if snapshot.Network.Interfaces == nil {
		snapshot.Network.Interfaces = []string{}
	}
	if snapshot.GPUs == nil {
		snapshot.GPUs = []GPU{}
	}
	count := min(historySize, collector.recent.size)
	snapshot.Network.History = make([]NetworkPoint, count)
	snapshot.DiskIO.History = make([]DiskPoint, count)
	for i := range count {
		point := collector.recent.at(collector.recent.size - count + i)
		snapshot.Network.History[i] = point.Network
		snapshot.DiskIO.History[i] = DiskPoint{Timestamp: point.Timestamp, DiskRates: point.DiskIO}
	}
	return snapshot
}

func History(period string) (MonitorHistory, error) {
	durations := map[string]time.Duration{"15m": 15 * time.Minute, "1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour}
	if period == "" {
		period = "15m"
	}
	duration, ok := durations[period]
	if !ok {
		return MonitorHistory{}, fmt.Errorf("监控范围必须为 15m、1h、6h 或 24h")
	}
	collector.RLock()
	defer collector.RUnlock()
	history := &collector.recent
	step := interval
	if period != "15m" {
		history = &collector.minutes
		step = minuteInterval
	}
	result := MonitorHistory{Range: period, IntervalSeconds: int(step.Seconds()), Points: make([]MonitorPoint, 0, history.size+1)}
	cutoff := time.Now().Add(-duration)
	for i := range history.size {
		point := history.at(i)
		if !point.Timestamp.Before(cutoff) {
			result.Points = append(result.Points, point)
		}
	}
	if history == &collector.minutes && collector.recent.size > 0 {
		latest := collector.recent.at(collector.recent.size - 1)
		if len(result.Points) == 0 || latest.Timestamp.After(result.Points[len(result.Points)-1].Timestamp) {
			result.Points = append(result.Points, latest)
		}
	}
	return result, nil
}

func cpuUsage(previous, current sample) CPU {
	total := difference(current.cpu.total, previous.cpu.total)
	idle := difference(current.cpu.idle, previous.cpu.idle)
	iowait := difference(current.cpu.iowait, previous.cpu.iowait)
	cpu := current.cpuInfo
	cpu.UsedPercent = percent(difference(total, idle+iowait), total)
	cpu.UserPercent = percent(difference(current.cpu.user, previous.cpu.user), total)
	cpu.SystemPercent = percent(difference(current.cpu.system, previous.cpu.system), total)
	cpu.IOWaitPercent = percent(iowait, total)
	cpu.IdlePercent = percent(idle, total)
	return cpu
}

func record(ctx context.Context, host Host, previous, current sample) {
	elapsed := current.at.Sub(previous.at).Seconds()
	host.UptimeSeconds = current.uptime
	snapshot := Snapshot{
		SampledAt: current.at, Host: host, Load: current.load,
		CPU:    cpuUsage(previous, current),
		Memory: current.memory, Disks: current.disks, GPUs: readGPUs(ctx),
		Network: Network{
			Interfaces:  make([]string, 0, len(current.network)),
			ByInterface: make(map[string]NetworkStats, len(current.network)),
		},
	}
	point := MonitorPoint{
		Timestamp: current.at, CPU: snapshot.CPU, Memory: current.memory, Load: current.load, GPUs: snapshot.GPUs,
		Network: NetworkPoint{Timestamp: current.at, ByInterface: make(map[string]NetworkRates, len(current.network))},
	}
	for name, totals := range current.network {
		rx, tx := rates(previous.network, name, totals, elapsed)
		nic := NetworkStats{NetworkRates: NetworkRates{rx, tx}, TotalRxBytes: totals.read, TotalTxBytes: totals.write}
		snapshot.Network.Interfaces = append(snapshot.Network.Interfaces, name)
		snapshot.Network.ByInterface[name] = nic
		snapshot.Network.All.TotalRxBytes += totals.read
		snapshot.Network.All.TotalTxBytes += totals.write
		snapshot.Network.All.RxBytesPerSec += rx
		snapshot.Network.All.TxBytesPerSec += tx
		point.Network.ByInterface[name] = nic.NetworkRates
	}
	sort.Strings(snapshot.Network.Interfaces)
	point.Network.NetworkRates = snapshot.Network.All.NetworkRates

	for name, totals := range current.diskIO {
		read, write := rates(previous.diskIO, name, totals, elapsed)
		snapshot.DiskIO.TotalReadBytes += totals.read
		snapshot.DiskIO.TotalWriteBytes += totals.write
		snapshot.DiskIO.ReadBytesPerSec += read
		snapshot.DiskIO.WriteBytesPerSec += write
	}
	point.DiskIO = snapshot.DiskIO.DiskRates
	processes := processUsage(previous, current)

	collector.Lock()
	collector.latest = snapshot
	collector.processes = processes
	collector.recent.add(point)
	if collector.lastMinute.at.IsZero() || current.at.Sub(collector.lastMinute.at) >= minuteInterval-interval/2 {
		baseline := collector.lastMinute
		if baseline.at.IsZero() {
			baseline = previous
		}
		collector.minutes.add(minutePoint(point, baseline, current))
		collector.lastMinute = current
	}
	collector.Unlock()
}

func minutePoint(point MonitorPoint, baseline, current sample) MonitorPoint {
	elapsed := current.at.Sub(baseline.at).Seconds()
	point.CPU = cpuUsage(baseline, current)
	point.Network = NetworkPoint{Timestamp: current.at, ByInterface: make(map[string]NetworkRates, len(current.network))}
	for name, totals := range current.network {
		rx, tx := rates(baseline.network, name, totals, elapsed)
		point.Network.ByInterface[name] = NetworkRates{rx, tx}
		point.Network.RxBytesPerSec += rx
		point.Network.TxBytesPerSec += tx
	}
	point.DiskIO = DiskRates{}
	for name, totals := range current.diskIO {
		read, write := rates(baseline.diskIO, name, totals, elapsed)
		point.DiskIO.ReadBytesPerSec += read
		point.DiskIO.WriteBytesPerSec += write
	}
	return point
}

func rates(previous map[string]counters, name string, current counters, elapsed float64) (float64, float64) {
	prior, ok := previous[name]
	if !ok || elapsed <= 0 {
		return 0, 0
	}
	return float64(difference(current.read, prior.read)) / elapsed, float64(difference(current.write, prior.write)) / elapsed
}

func difference(current, previous uint64) uint64 {
	if current < previous {
		return 0
	}
	return current - previous
}

func percent(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(used) * 100 / float64(total)
}
