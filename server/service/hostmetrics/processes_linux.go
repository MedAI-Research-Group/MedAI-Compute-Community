package hostmetrics

import (
	"cmp"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tklauser/go-sysconf"
	"golang.org/x/sys/unix"
)

type Process struct {
	PID           int       `json:"pid"`
	PPID          int       `json:"ppid"`
	Name          string    `json:"name"`
	User          string    `json:"user"`
	UID           uint32    `json:"uid"`
	State         string    `json:"state"`
	CPUPercent    float64   `json:"cpuPercent"`
	MemoryBytes   uint64    `json:"memoryBytes"`
	MemoryPercent float64   `json:"memoryPercent"`
	Threads       int       `json:"threads"`
	StartedAt     time.Time `json:"startedAt"`
	StartTicks    uint64    `json:"startTicks"`
	CommandLine   string    `json:"commandLine"`
}

type processReading struct {
	Process
	ticks uint64
}

var userNames sync.Map
var ticksPerSecond = func() uint64 {
	ticks, err := sysconf.Sysconf(sysconf.SC_CLK_TCK)
	if err != nil || ticks <= 0 {
		return 100
	}
	return uint64(ticks)
}()

func processUser(uid uint32) string {
	if cached, ok := userNames.Load(uid); ok {
		return cached.(string)
	}
	name := strconv.FormatUint(uint64(uid), 10)
	if account, err := user.LookupId(name); err == nil {
		name = account.Username
	}
	userNames.Store(uid, name)
	return name
}

func readProcessSamples() map[int]processReading {
	dir, _ := os.ReadDir("/proc")
	rows := make(map[int]processReading)
	for _, entry := range dir {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || !entry.IsDir() {
			continue
		}
		if process, err := readProcess(pid); err == nil {
			rows[pid] = process
		}
	}
	return rows
}

func procPath(pid int, name string) string {
	return "/proc/" + strconv.Itoa(pid) + "/" + name
}

func readProcess(pid int) (processReading, error) {
	data, err := os.ReadFile(procPath(pid, "stat"))
	if err != nil {
		return processReading{}, err
	}
	line := string(data)
	start, end := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
	if start < 0 || start >= end {
		return processReading{}, fs.ErrInvalid
	}
	fields := strings.Fields(line[end+1:])
	if len(fields) < 22 {
		return processReading{}, fs.ErrInvalid
	}
	var uid uint32
	found := false
	_ = scan(procPath(pid, "status"), func(line string) {
		if value, ok := strings.CutPrefix(line, "Uid:"); ok {
			if entries := strings.Fields(value); len(entries) > 0 {
				if n, err := strconv.ParseUint(entries[0], 10, 32); err == nil {
					uid = uint32(n)
					found = true
				}
			}
		}
	})
	if !found {
		var stat unix.Stat_t
		if err := unix.Stat(procPath(pid, ""), &stat); err != nil {
			return processReading{}, err
		}
		uid = stat.Uid
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil || ppid < 0 {
		return processReading{}, fs.ErrInvalid
	}
	threads, err := strconv.Atoi(fields[17])
	if err != nil || threads < 0 {
		return processReading{}, fs.ErrInvalid
	}
	return processReading{
		Process: Process{
			PID: pid, PPID: ppid, Name: line[start+1 : end],
			State: fields[0], UID: uid, User: processUser(uid), Threads: threads,
			StartTicks: number(fields[19]), MemoryBytes: number(fields[21]) * uint64(os.Getpagesize()),
		},
		ticks: number(fields[11]) + number(fields[12]),
	}, nil
}

func processUsage(previous, current sample) []Process {
	total := difference(current.cpu.total, previous.cpu.total)
	processes := make([]Process, 0, len(current.processes))
	for pid, reading := range current.processes {
		process := reading.Process
		measureProcess(&process, current.boot, current.memory.TotalBytes)
		if before, ok := previous.processes[pid]; ok && before.StartTicks == process.StartTicks {
			process.CPUPercent = percent(difference(reading.ticks, before.ticks), total) * float64(current.cores)
		}
		processes = append(processes, process)
	}
	return processes
}

func measureProcess(process *Process, boot int64, memory uint64) {
	if boot > 0 {
		ticks := process.StartTicks
		process.StartedAt = time.Unix(boot+int64(ticks/ticksPerSecond), int64(ticks%ticksPerSecond)*int64(time.Second)/int64(ticksPerSecond))
	}
	process.MemoryPercent = percent(process.MemoryBytes, memory)
}

func findProcesses(query, sortBy string, limit int) []Process {
	collector.RLock()
	defer collector.RUnlock()
	results := make([]Process, 0, len(collector.processes))
	for _, process := range collector.processes {
		if query == "" || strings.Contains(strings.ToLower(process.Name), query) ||
			strings.Contains(strings.ToLower(process.User), query) || strconv.Itoa(process.PID) == query {
			results = append(results, process)
		}
	}
	slices.SortFunc(results, func(a, b Process) int {
		switch sortBy {
		case "cpu":
			return cmp.Or(cmp.Compare(b.CPUPercent, a.CPUPercent), cmp.Compare(a.PID, b.PID))
		case "memory":
			return cmp.Or(cmp.Compare(b.MemoryBytes, a.MemoryBytes), cmp.Compare(a.PID, b.PID))
		default:
			return cmp.Compare(a.PID, b.PID)
		}
	})
	return results[:min(limit, len(results))]
}

func Processes(query, sortBy string, limit int) []Process {
	processes := findProcesses(strings.ToLower(strings.TrimSpace(query)), sortBy, limit)
	for i := range processes {
		processes[i].CommandLine = readCommandLine(processes[i].PID)
	}
	return processes
}

type ProcessRanking struct {
	CPU    []Process `json:"cpu"`
	Memory []Process `json:"memory"`
}

func TopProcesses() *ProcessRanking {
	return &ProcessRanking{CPU: findProcesses("", "cpu", 5), Memory: findProcesses("", "memory", 5)}
}

func ProcessDetail(pid int) (Process, error) {
	reading, err := readProcess(pid)
	if err != nil {
		return Process{}, err
	}
	process := reading.Process
	collector.RLock()
	measureProcess(&process, collector.lastMinute.boot, collector.latest.Memory.TotalBytes)
	for _, latest := range collector.processes {
		if latest.PID == pid && latest.StartTicks == process.StartTicks {
			process.CPUPercent = latest.CPUPercent
			break
		}
	}
	collector.RUnlock()
	process.CommandLine = readCommandLine(pid)
	return process, nil
}

func readCommandLine(pid int) string {
	file, err := os.Open(procPath(pid, "cmdline"))
	if err != nil {
		return ""
	}
	defer file.Close()
	data, _ := io.ReadAll(io.LimitReader(file, 8<<10))
	return strings.ReplaceAll(strings.TrimRight(string(data), "\x00"), "\x00", " ")
}

func Terminate(pid int, expectedStart uint64) error {
	if pid <= 1 || pid == os.Getpid() {
		return errors.New("系统核心进程和算力平台服务进程不可终止")
	}
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return processSignalError(err)
	}
	defer unix.Close(fd)
	current, err := readProcess(pid)
	if err != nil {
		return processSignalError(err)
	}
	if expectedStart != 0 && expectedStart != current.StartTicks {
		return errors.New("此 PID 已被其他进程使用，请刷新进程列表")
	}
	return processSignalError(unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0))
}

func processSignalError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrPermission):
		return errors.New("系统权限不足，无法终止由 root 或其他用户运行的进程")
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, unix.ESRCH):
		return errors.New("进程已退出，请刷新进程列表")
	default:
		return errors.New("系统未能终止该进程")
	}
}
