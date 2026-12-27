package hostmetrics

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type Host struct {
	Hostname      string `json:"hostname"`
	OS            string `json:"os"`
	Kernel        string `json:"kernel"`
	Arch          string `json:"arch"`
	IP            string `json:"ip"`
	BootTime      string `json:"bootTime"`
	UptimeSeconds uint64 `json:"uptimeSeconds"`
}

type Load struct {
	Load1       float64 `json:"load1"`
	Load5       float64 `json:"load5"`
	Load15      float64 `json:"load15"`
	CPUCores    int     `json:"cpuCores"`
	LoadPercent float64 `json:"loadPercent"`
}

type CPU struct {
	Cores         int     `json:"cores"`
	UsedPercent   float64 `json:"usedPercent"`
	ModelName     string  `json:"modelName"`
	PhysicalCores int     `json:"physicalCores"`
	LogicalCores  int     `json:"logicalCores"`
	MHz           float64 `json:"mhz"`
	UserPercent   float64 `json:"userPercent"`
	SystemPercent float64 `json:"systemPercent"`
	IOWaitPercent float64 `json:"iowaitPercent"`
	IdlePercent   float64 `json:"idlePercent"`
}

type Memory struct {
	TotalBytes      uint64  `json:"totalBytes"`
	UsedBytes       uint64  `json:"usedBytes"`
	AvailableBytes  uint64  `json:"availableBytes"`
	UsedPercent     float64 `json:"usedPercent"`
	FreeBytes       uint64  `json:"freeBytes"`
	SharedBytes     uint64  `json:"sharedBytes"`
	CachedBytes     uint64  `json:"cachedBytes"`
	BuffersBytes    uint64  `json:"buffersBytes"`
	SwapTotalBytes  uint64  `json:"swapTotalBytes"`
	SwapUsedBytes   uint64  `json:"swapUsedBytes"`
	SwapFreeBytes   uint64  `json:"swapFreeBytes"`
	SwapUsedPercent float64 `json:"swapUsedPercent"`
}

type Disk struct {
	Allocation        *DiskAllocation `json:"allocation,omitempty"`
	Mount             string          `json:"mount"`
	TotalBytes        uint64          `json:"totalBytes"`
	UsedBytes         uint64          `json:"usedBytes"`
	AvailBytes        uint64          `json:"availBytes"`
	UsedPercent       float64         `json:"usedPercent"`
	Device            string          `json:"device"`
	FSType            string          `json:"fsType"`
	InodesTotal       uint64          `json:"inodesTotal"`
	InodesUsed        uint64          `json:"inodesUsed"`
	InodesFree        uint64          `json:"inodesFree"`
	InodesUsedPercent float64         `json:"inodesUsedPercent"`
	Unavailable       string          `json:"unavailable,omitempty"`
}

type counters struct {
	read, write uint64
}

type sample struct {
	at        time.Time
	cpu       cpuTicks
	cpuInfo   CPU
	cores     int
	boot      int64
	uptime    uint64
	load      Load
	memory    Memory
	disks     []Disk
	network   map[string]counters
	diskIO    map[string]counters
	processes map[int]processReading
}

type cpuTicks struct {
	total, user, system, iowait, idle uint64
}

func readSample() (sample, error) {
	s := sample{at: time.Now(), network: make(map[string]counters), diskIO: make(map[string]counters)}
	err := scan("/proc/stat", func(line string) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			return
		}
		name := fields[0]
		switch {
		case name == "cpu" && len(fields) >= 9:
			// Guest time is already included in user and nice.
			for _, field := range fields[1:9] {
				s.cpu.total += number(field)
			}
			s.cpu.user = number(fields[1]) + number(fields[2])
			s.cpu.system = number(fields[3]) + number(fields[6]) + number(fields[7])
			s.cpu.idle, s.cpu.iowait = number(fields[4]), number(fields[5])
		case strings.HasPrefix(name, "cpu") && len(name) > 3:
			s.cores++
		case name == "btime" && len(fields) == 2:
			if boot, err := strconv.ParseInt(fields[1], 10, 64); err == nil && boot >= 0 {
				s.boot = boot
			}
		}
	})
	if err != nil {
		return s, err
	}
	if s.cores < 1 || s.cpu.total == 0 || s.boot == 0 {
		return s, fmt.Errorf("incomplete /proc/stat")
	}
	s.cpuInfo = cpuDetails(s.cores)
	load, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return s, err
	}
	if _, err := fmt.Sscanf(string(load), "%f %f %f", &s.load.Load1, &s.load.Load5, &s.load.Load15); err != nil {
		return s, fmt.Errorf("read /proc/loadavg: %w", err)
	}
	s.load.CPUCores = s.cores
	s.load.LoadPercent = s.load.Load1 * 100 / float64(s.cores)

	uptime, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return s, err
	}
	var seconds float64
	if _, err := fmt.Sscanf(string(uptime), "%f", &seconds); err != nil {
		return s, fmt.Errorf("read /proc/uptime: %w", err)
	}
	s.uptime = uint64(seconds)

	err = scan("/proc/meminfo", func(line string) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return
		}
		value := number(fields[1]) * 1024
		switch fields[0] {
		case "MemTotal:":
			s.memory.TotalBytes = value
		case "MemAvailable:":
			s.memory.AvailableBytes = value
		case "MemFree:":
			s.memory.FreeBytes = value
		case "Shmem:":
			s.memory.SharedBytes = value
		case "Cached:":
			s.memory.CachedBytes = value
		case "Buffers:":
			s.memory.BuffersBytes = value
		case "SwapTotal:":
			s.memory.SwapTotalBytes = value
		case "SwapFree:":
			s.memory.SwapFreeBytes = value
		}
	})
	if err != nil {
		return s, err
	}
	s.memory.UsedBytes = difference(s.memory.TotalBytes, s.memory.AvailableBytes)
	s.memory.UsedPercent = percent(s.memory.UsedBytes, s.memory.TotalBytes)
	s.memory.SwapUsedBytes = difference(s.memory.SwapTotalBytes, s.memory.SwapFreeBytes)
	s.memory.SwapUsedPercent = percent(s.memory.SwapUsedBytes, s.memory.SwapTotalBytes)

	mounts, err := mountTable()
	if err != nil {
		return s, err
	}
	for _, mount := range []string{"/", "/data"} {
		spec := filesystemAt(mounts, mount)
		spec.Mount = mount
		s.disks = append(s.disks, measuredDisk(spec, mounts))
	}

	err = scan("/proc/net/dev", func(line string) {
		name, values, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		fields := strings.Fields(values)
		if ok && name != "lo" && len(fields) >= 16 {
			s.network[name] = counters{number(fields[0]), number(fields[8])}
		}
	})
	if err != nil {
		return s, err
	}

	devices, err := physicalDevices()
	if err != nil {
		return s, err
	}
	physical := make(map[string]bool, len(devices))
	for _, device := range devices {
		physical[device] = true
	}
	err = scan("/proc/diskstats", func(line string) {
		const sectorBytes = 512 // Linux diskstats units, regardless of sector size.
		fields := strings.Fields(line)
		if len(fields) >= 14 && physical[fields[2]] {
			s.diskIO[fields[2]] = counters{number(fields[5]) * sectorBytes, number(fields[9]) * sectorBytes}
		}
	})
	s.processes = readProcessSamples()
	return s, err
}

func cpuDetails(logical int) CPU {
	result := CPU{Cores: logical, LogicalCores: logical, PhysicalCores: logical}
	pairs := make(map[[2]string]bool)
	var physical, core string
	var frequencies int
	record := func() {
		if physical != "" && core != "" {
			pairs[[2]string{physical, core}] = true
		}
		physical, core = "", ""
	}
	_ = scan("/proc/cpuinfo", func(line string) {
		if strings.TrimSpace(line) == "" {
			record()
			return
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			return
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "model name", "Hardware":
			if result.ModelName == "" {
				result.ModelName = value
			}
		case "physical id":
			physical = value
		case "core id":
			core = value
		case "cpu MHz":
			if mhz, err := strconv.ParseFloat(value, 64); err == nil {
				result.MHz += mhz
				frequencies++
			}
		}
	})
	record()
	if len(pairs) > 0 {
		result.PhysicalCores = len(pairs)
	}
	if frequencies > 0 {
		result.MHz /= float64(frequencies)
	}
	return result
}

func readHost(ip string, boot int64) (Host, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return Host{}, err
	}
	var uts unix.Utsname
	if err := unix.Uname(&uts); err != nil {
		return Host{}, err
	}
	prettyName := ""
	if err := scan("/etc/os-release", func(line string) {
		if value, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			prettyName = strings.Trim(value, "\"'")
		}
	}); err != nil {
		return Host{}, err
	}
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return Host{}, err
	}
	return Host{
		Hostname: hostname, OS: prettyName, IP: ip,
		Kernel: unix.ByteSliceToString(uts.Release[:]), Arch: unix.ByteSliceToString(uts.Machine[:]),
		BootTime: time.Unix(boot, 0).In(zone).Format(time.RFC3339),
	}, nil
}

func number(field string) uint64 {
	value, _ := strconv.ParseUint(field, 10, 64)
	return value
}

func scan(path string, visit func(string)) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		visit(lines.Text())
	}
	return lines.Err()
}
