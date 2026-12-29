package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/initialize"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/hostmetrics"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"go.uber.org/zap"
)

func (f fileFixture) testHostFilesAndRoles(t *testing.T) {
	dir := t.TempDir()
	hostPath := func(action, name string) string {
		return "/hostSystem/files/" + action + "?path=" + url.QueryEscape(name)
	}
	for _, name := range []string{"example.txt", "config.yaml", "records.db", "records.db-wal", "records.db-shm", "sso.env", "jumpbox_host_key", "jumpbox-host-key", "example.pem", "example.key"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("test fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		if name != "example.txt" {
			expectFileResponse(t, f.call("GET", hostPath("content", filepath.Join(dir, name)), f.admin, "", nil, nil), 7, nil)
		}
	}
	for name, target := range map[string]string{"shortcut": "config.yaml", "kernel": "/proc/self", "root-alias": "/"} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	expectFileResponse(t, f.call("GET", hostPath("list", "/"), f.admin, "", nil, nil), 0, nil)
	var aliasedRoot struct{ Entries []struct{ Name string } }
	expectFileResponse(t, f.call("GET", hostPath("list", filepath.Join(dir, "root-alias")), f.admin, "", nil, nil), 0, &aliasedRoot)
	for _, entry := range aliasedRoot.Entries {
		if slices.Contains([]string{"proc", "sys", "dev"}, entry.Name) {
			t.Fatalf("protected root directory visible through an alias: %s", entry.Name)
		}
	}
	for _, name := range []string{"/proc", "/sys", "/dev", "relative", "/tmp/../proc", filepath.Join(dir, "kernel")} {
		expectFileResponse(t, f.call("GET", hostPath("list", name), f.admin, "", nil, nil), 7, nil)
	}
	for _, name := range []string{"/proc/version", "/sys/kernel", "/dev/null", filepath.Join(dir, "shortcut")} {
		expectFileResponse(t, f.call("GET", hostPath("raw", name), f.admin, "", nil, nil), 7, nil)
	}
	var listing struct{ Entries []struct{ Name string } }
	expectFileResponse(t, f.call("GET", hostPath("list", dir), f.admin, "", nil, nil), 0, &listing)
	if len(listing.Entries) != 2 || listing.Entries[0].Name != "root-alias" || listing.Entries[1].Name != "example.txt" {
		t.Fatalf("protected files were listed: %+v", listing)
	}
	t.Run("distinguish readable and inaccessible directories", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("host filesystem permissions require an unprivileged test account")
		}
		parent := t.TempDir()
		open := filepath.Join(parent, "read-only")
		blocked := filepath.Join(parent, "restricted")
		for directory, mode := range map[string]os.FileMode{open: 0500, blocked: 0} {
			if err := os.Mkdir(directory, mode); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() { _ = os.Chmod(blocked, 0700) })
		var list struct {
			Entries []struct {
				Name     string
				Readable bool
			}
		}
		expectFileResponse(t, f.call("GET", hostPath("list", parent), f.admin, "", nil, nil), 0, &list)
		if len(list.Entries) != 2 || list.Entries[0].Name != "read-only" || !list.Entries[0].Readable || list.Entries[1].Readable {
			t.Fatalf("could not distinguish readable from restricted entries: %+v", list)
		}
		var readOnly struct{ Writable bool }
		expectFileResponse(t, f.call("GET", hostPath("list", open), f.admin, "", nil, nil), 0, &readOnly)
		if readOnly.Writable {
			t.Fatal("read-only directory was reported as writable")
		}
		message := expectFileResponse(t, f.call("GET", hostPath("list", blocked), f.admin, "", nil, nil), 7, nil)
		if !strings.Contains(message, "服务账户没有读取或进入此目录的权限") {
			t.Fatalf("expected directory-specific permission error, got %q", message)
		}
	})
	edit := map[string]string{"path": filepath.Join(dir, "example.txt"), "content": "private-host-file"}
	expectFileResponse(t, f.json("PUT", "/hostSystem/files/content", f.admin, edit), 0, nil)
	edit["path"] = filepath.Join(dir, "shortcut")
	expectFileResponse(t, f.json("PUT", "/hostSystem/files/content", f.admin, edit), 7, nil)
	expectFileResponse(t, f.json("POST", "/hostSystem/files/rename", f.admin, map[string]string{
		"path": filepath.Join(dir, "example.txt"), "target": filepath.Join(dir, "blocked.key"),
	}), 7, nil)
	expectFileResponse(t, f.json("DELETE", "/hostSystem/files/delete", f.admin, map[string]string{"path": dir}), 7, nil)
	var record system.SysOperationRecord
	if err := f.db.Where("path = ?", "/api/hostSystem/files/content").First(&record).Error; err != nil || record.Body != "[文件内容已省略]" || strings.Contains(record.Resp, "private-host-file") {
		t.Fatalf("host file content was recorded: %v", err)
	}

	type menu struct {
		Name     string
		Children []menu
	}
	var menus struct{ Menus []menu }
	want := []string{"hostFiles", "hostMonitor", "hostProcesses", "hostSsh", "hostDisk", "hostAudit", "portForward"}
	if err := f.db.Model(&system.SysBaseMenu{}).Where("name = ?", "portForward").Updates(map[string]any{"parent_id": 0, "sort": 3}).Error; err != nil {
		t.Fatal(err)
	}
	// Upgrading an existing installation twice must retain a single menu group
	// and remove an obsolete grant for a read-only role.
	if _, err := utils.GetCasbin().AddPolicy("9002", "/hostSystem/monitor", "GET"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := initialize.EnsureMedAIReadOnlyRoles(); err != nil {
			t.Fatal(err)
		}
	}
	expectFileResponse(t, f.call("POST", "/menu/getMenu", f.admin, "", nil, nil), 0, &menus)
	groups := 0
	for _, row := range menus.Menus {
		if row.Name == "portForward" {
			t.Fatal("port forwarding still appears at the top level")
		}
		if row.Name != "hostSystem" {
			continue
		}
		groups++
		var got []string
		for _, child := range row.Children {
			got = append(got, child.Name)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("incorrect system menu: %v", got)
		}
	}
	if groups != 1 {
		t.Fatalf("wanted a single admin-only system menu, got %d", groups)
	}
	operations := [][2]string{
		{"GET", "/files/list"}, {"GET", "/files/content"}, {"GET", "/files/raw"}, {"PUT", "/files/content"},
		{"POST", "/files/create"}, {"POST", "/files/mkdir"}, {"POST", "/files/rename"}, {"POST", "/files/upload"}, {"DELETE", "/files/delete"},
		{"GET", "/monitor"}, {"GET", "/processes"}, {"GET", "/processes/1"}, {"POST", "/processes/1/kill"},
		{"GET", "/ssh/overview"}, {"GET", "/ssh/account"}, {"GET", "/disk/overview"}, {"POST", "/disk/prune"},
	}
	for _, authority := range []uint{system.MedAIReadOnlyAuthority, system.MedAILegacyAuthority} {
		_, token := f.tokenFor(t, authority)
		menus.Menus = nil
		expectFileResponse(t, f.call("POST", "/menu/getMenu", token, "", nil, nil), 0, &menus)
		var names []string
		for _, row := range menus.Menus {
			names = append(names, row.Name)
		}
		expected := []string{"dashboard", "instance", "workDirectories", "datasets", "models"}
		if authority == system.MedAIMemberAuthority {
			expected = append(expected, "transfers")
		}
		if !slices.Equal(names, expected) {
			t.Fatalf("system menus leaked to authority %d: %v", authority, names)
		}
		for _, op := range operations {
			message := expectFileResponse(t, f.call(op[0], "/hostSystem"+op[1], token, "", nil, nil), 7, nil)
			if message != "没有权限" {
				t.Fatalf("authority %d reached %s %s", authority, op[0], op[1])
			}
		}
	}
}

func (f fileFixture) testHostOperations(t *testing.T) {
	sample := filepath.Join(t.TempDir(), "gpus.csv")
	if err := os.WriteFile(sample, []byte("0, NVIDIA L20, 256, 46068, 12, 31.25\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDAI_GPU_METRICS_FILE", sample)
	child := exec.Command("sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := hostmetrics.Start(ctx, "127.0.0.1", zap.NewNop()); err != nil {
		t.Fatal(err)
	}

	var data map[string]json.RawMessage
	expectFileResponse(t, f.call("GET", "/system/hostMetrics", f.admin, "", nil, nil), 0, &data)
	checkGPU := func() {
		t.Helper()
		var cards []hostmetrics.GPU
		if err := json.Unmarshal(data["gpus"], &cards); err != nil || len(cards) != 1 ||
			cards[0].Name != "NVIDIA L20" || cards[0].TemperatureC == nil || *cards[0].TemperatureC != 31.25 {
			t.Fatalf("unexpected GPU metrics: %s", data["gpus"])
		}
	}
	checkGPU()
	for section, fields := range map[string][]string{
		"cpu":          {"modelName", "physicalCores", "logicalCores", "mhz", "userPercent", "systemPercent", "iowaitPercent", "idlePercent"},
		"memory":       {"freeBytes", "sharedBytes", "cachedBytes", "buffersBytes", "swapTotalBytes", "swapUsedBytes", "swapFreeBytes", "swapUsedPercent"},
		"topProcesses": {"cpu", "memory"},
	} {
		requireKeys(t, data[section], fields...)
	}
	var disks []json.RawMessage
	if err := json.Unmarshal(data["disks"], &disks); err != nil || len(disks) == 0 {
		t.Fatal("no dashboard disk stats")
	}
	requireKeys(t, disks[0], "device", "fsType", "inodesTotal", "inodesUsed", "inodesFree", "inodesUsedPercent")
	var top struct{ CPU, Memory []struct{ PID int } }
	if err := json.Unmarshal(data["topProcesses"], &top); err != nil || len(top.CPU) == 0 || len(top.CPU) > 5 || len(top.Memory) == 0 || len(top.Memory) > 5 {
		t.Fatalf("unexpected process summary: %+v, %v", top, err)
	}
	for _, authority := range []uint{system.MedAIReadOnlyAuthority, system.MedAILegacyAuthority} {
		_, token := f.tokenFor(t, authority)
		data = nil
		expectFileResponse(t, f.call("GET", "/system/hostMetrics", token, "", nil, nil), 0, &data)
		checkGPU()
		if _, found := data["topProcesses"]; found {
			t.Fatalf("process ranking leaked to authority %d", authority)
		}
	}
	for _, period := range []string{"15m", "1h", "6h", "24h"} {
		var history struct {
			Range  string
			Points []json.RawMessage
		}
		expectFileResponse(t, f.call("GET", "/hostSystem/monitor?range="+period, f.admin, "", nil, nil), 0, &history)
		if history.Range != period || len(history.Points) == 0 {
			t.Fatalf("missing live monitor samples for %s", period)
		}
		requireKeys(t, history.Points[0], "timestamp", "cpu", "memory", "load", "network", "diskIo", "gpus")
	}
	expectFileResponse(t, f.call("GET", "/hostSystem/monitor?range=7d", f.admin, "", nil, nil), 7, nil)
	pid := child.Process.Pid
	var list struct {
		Processes []struct {
			PID               int
			Name, CommandLine string
		}
	}
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/hostSystem/processes?q=%d&sort=memory&limit=1", pid), f.admin, "", nil, nil), 0, &list)
	if len(list.Processes) != 1 || list.Processes[0].PID != pid || list.Processes[0].Name != "sleep" {
		t.Fatalf("unexpected search result: %+v", list)
	}
	var detail json.RawMessage
	processURL := fmt.Sprintf("/hostSystem/processes/%d", pid)
	expectFileResponse(t, f.call("GET", processURL, f.admin, "", nil, nil), 0, &detail)
	requireKeys(t, detail, "pid", "ppid", "name", "user", "state", "cpuPercent", "memoryBytes", "memoryPercent", "threads", "startedAt", "commandLine")
	expectFileResponse(t, f.json("POST", processURL+"/kill", f.admin, map[string]any{}), 0, nil)
	if err := child.Wait(); err == nil {
		t.Fatal("expected the process to be terminated by SIGTERM")
	}
	expectFileResponse(t, f.call("GET", processURL, f.admin, "", nil, nil), 7, nil)
	expectFileResponse(t, f.json("POST", "/hostSystem/processes/1/kill", f.admin, nil), 7, nil)
	var sshData json.RawMessage
	expectFileResponse(t, f.call("GET", "/hostSystem/ssh/overview", f.admin, "", nil, nil), 0, &sshData)
	requireKeys(t, sshData, "sshd", "jumpbox", "instances")
	var account json.RawMessage
	expectFileResponse(t, f.call("GET", "/hostSystem/ssh/account", f.admin, "", nil, nil), 0, &account)
	requireKeys(t, account, "available")
	var diskData json.RawMessage
	expectFileResponse(t, f.call("GET", "/hostSystem/disk/overview", f.admin, "", nil, nil), 0, &diskData)
	requireKeys(t, diskData, "mounts", "blockDevices", "docker", "workspaces")
}

func requireKeys(t *testing.T, data json.RawMessage, keys ...string) {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatalf("expected metrics object: %s (%v)", data, err)
	}
	for _, key := range keys {
		if _, found := fields[key]; !found {
			t.Errorf("missing %q in %s", key, data)
		}
	}
}
