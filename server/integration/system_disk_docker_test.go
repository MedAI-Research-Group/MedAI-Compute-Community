package integration

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/google/uuid"
)

// Only run on dedicated test nodes with disposable Docker storage.
func (f fileFixture) testDockerDisk(t *testing.T) {
	mode := os.Getenv("MEDAI_TEST_SYSTEM_DISK")
	if mode == "" {
		t.Skip("requires an isolated supported or unsupported Docker node")
	}
	tag := os.Getenv("MEDAI_TEST_SSH_DOCKER_IMAGE")
	if (mode != "supported" && mode != "unsupported") || tag == "" || os.Getenv("MEDAI_SYSTEM_DISK_PROBE_IMAGE") == "" {
		t.Fatal("set the storage mode and both test images")
	}
	t.Setenv("EVAL_WORKSPACE_ROOT", t.TempDir())
	node := computenode.ComputeNode{Name: ptr("isolated"), DockerAddress: ptr("unix:///var/run/docker.sock"), UseTls: ptr(false), IsOnShelf: ptr(true), Cpu: ptr(int64(4)), Memory: ptr(int64(4)), SystemDisk: ptr(int64(3))}
	image := imageregistry.ImageRegistry{Name: ptr("isolated"), Address: &tag, IsOnShelf: ptr(true)}
	for _, r := range []any{&node, &image} {
		if err := f.db.Create(r).Error; err != nil {
			t.Fatal(err)
		}
	}
	owner, admin := f.tokenFor(t, system.MedAIAdminAuthority)
	quotaRoot := os.Getenv("MEDAI_TEST_PROJECT_ROOT")
	if quotaRoot != "" {
		if !strings.HasPrefix(quotaRoot, "/tmp/medai-docker.") || !strings.HasSuffix(quotaRoot, "/data/medai-quota-test") || filepath.Clean(quotaRoot) != quotaRoot || os.Getenv("MEDAI_TEST_ISOLATED_NETWORK") != "1" {
			t.Fatal("requires disposable storage runner")
		}
		t.Setenv("MEDAI_PROJECT_QUOTA", "1")
		for key, name := range map[string]string{"EVAL_WORKSPACE_ROOT": "work", "EVAL_DATASETS_ROOT": "datasets"} {
			dir := filepath.Join(quotaRoot, name)
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv(key, dir)
		}
		code := 0
		if mode == "unsupported" {
			code = 7
		}
		for _, kind := range []string{"workspace", "private", "public"} {
			expectFileResponse(t, f.json("PUT", "/instance/storageQuota", admin, map[string]any{"kind": kind, "ownerId": 0, "limitGiB": 1}), code, nil)
		}
		if mode == "supported" {
			f.checkProjectDatasets(t)
		}
	}
	const route = "/instance/systemDisk"
	expectFileResponse(t, f.json("PUT", route, admin, map[string]any{"ownerId": owner, "limitGiB": 2}), 0, nil)
	check := func(reserved int64) {
		t.Helper()
		var report struct {
			Supported bool
			Reason    string
			Accounts  []struct {
				OwnerID     uint
				ReservedGiB int64
				UsedBytes   *int64
				Unverified  int
			}
		}
		expectFileResponse(t, f.call("GET", route, admin, "", nil, nil), 0, &report)
		if report.Supported != (mode == "supported") || !report.Supported && !strings.Contains(report.Reason, "驱动") && !strings.Contains(report.Reason, "拒绝系统盘限额") && !strings.Contains(report.Reason, "写满") {
			t.Fatalf("unexpected probe: %s", report.Reason)
		}
		for _, a := range report.Accounts {
			if a.OwnerID == owner && a.ReservedGiB == reserved && a.Unverified == 0 && a.UsedBytes != nil {
				return
			}
		}
		t.Fatalf("expected %d GiB reserved for test owner", reserved)
	}
	check(0)
	type created struct {
		ID            uint
		ContainerName string
	}
	create := func() created {
		t.Helper()
		body := map[string]any{"name": "disk-" + uuid.NewString()[:12], "imageId": image.ID, "nodeId": node.ID, "specMode": "custom", "customCpuCores": 1, "customMemoryGb": 1, "customSystemDiskGb": 1}
		res := f.json("POST", "/instance/createInstance", admin, body)
		if mode == "unsupported" {
			if msg := expectFileResponse(t, res, 7, nil); !strings.Contains(msg, "系统盘") {
				t.Fatal(msg)
			}
			return created{}
		}
		var result created
		expectFileResponse(t, res, 0, &result)
		if result.ID == 0 || result.ContainerName == "" {
			t.Fatal("missing instance")
		}
		t.Cleanup(func() {
			if exec.Command("docker", "inspect", result.ContainerName).Run() == nil {
				dockerOutput(t, "rm", "-f", result.ContainerName)
			}
		})
		return result
	}
	first := create()
	if mode == "unsupported" {
		check(0)
		return
	}
	second := create()
	check(2)
	if quotaRoot != "" {
		dockerOutput(t, "exec", first.ContainerName, "python3", "-c", `import fcntl, os, errno
fd=os.open('/data',os.O_RDONLY)
for cmd in (0x401c5820,0x40086602,0x40046602):
    try: fcntl.ioctl(fd,cmd,bytes(28))
    except OSError as e: assert e.errno==errno.EPERM, e
    else: raise AssertionError('project attributes writable')
with open('/data/first','wb') as f: os.posix_fallocate(f.fileno(),0,650<<20)`)
		dockerOutput(t, "exec", second.ContainerName, "python3", "-c", `import os,errno
with open('/data/second','wb') as f:
    try: os.posix_fallocate(f.fileno(),0,500<<20)
    except OSError as e: assert e.errno in (errno.EDQUOT,errno.ENOSPC)
    else: raise AssertionError('per-account aggregate exceeded')`)
		dockerOutput(t, "exec", first.ContainerName, "rm", "/data/first")
		dockerOutput(t, "exec", second.ContainerName, "sh", "-ec", "echo ok >/data/second")
	}
	if !t.Run("system disk boundary", func(t *testing.T) {
		// Reserve the exact extent before writing to avoid speculative XFS
		// allocations beyond the limit. Verify real writes and the final sync.
		dockerOutput(t, "exec", first.ContainerName, "python3", "-c", `import os
with open('/tmp/test-fill','wb',buffering=0) as f:
    os.posix_fallocate(f.fileno(),0,960<<20)
    chunk=bytes(1<<20)
    # Keep the dirty page cache bounded in this 1 GiB memory cgroup.
    for _ in range(30):
        for _ in range(32):
            if f.write(chunk)!=len(chunk): raise IOError('short write')
        os.fsync(f.fileno())
        os.posix_fadvise(f.fileno(),0,0,os.POSIX_FADV_DONTNEED)`)
		dockerOutput(t, "exec", first.ContainerName, "sh", "-ec", `cd /tmp
 export LC_ALL=C
 if msg=$(dd if=/dev/zero of=test-overflow bs=4096 count=32768 conv=fsync 2>&1); then exit 1; fi
 case "$msg" in *"Disk quota exceeded"*|*"No space left on device"*) ;; *) exit 2 ;; esac`)
		dockerOutput(t, "exec", first.ContainerName, "sh", "-ec", `cd /tmp
 set -- $(stat -f -c '%b %S %a' .)
 test "$#" -eq 3
 test "$(($1 * $2))" -eq 1073741824
 test "$(($3 * $2))" -lt 1048576`)
		dockerOutput(t, "exec", first.ContainerName, "sh", "-ec", "echo retained >/data/disk-test; test \"$(wc -c </tmp/test-fill)\" -eq 1006632960")
		dockerOutput(t, "exec", second.ContainerName, "sh", "-ec", "echo writable >/tmp/other")
		dockerOutput(t, "exec", first.ContainerName, "sh", "-ec", "rm /tmp/test-fill /tmp/test-overflow; echo recovered >/tmp/after")
	}) {
		// Keep the retention and client checks independent of a failed fill.
		dockerOutput(t, "exec", first.ContainerName, "sh", "-ec", "echo retained >/data/disk-test")
	}
	if _, err := utils.GetCasbin().AddPolicy("888", "/instance/deleteInstance", "DELETE"); err != nil {
		t.Fatal(err)
	}
	for i, target := range []created{first, second} {
		expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", target.ID), admin, "", nil, nil), 0, nil)
		check(int64(1 - i))
	}
	if quotaRoot != "" {
		var data struct {
			Accounts []struct {
				OwnerID   uint
				Workspace struct {
					Enforced               bool
					ActiveBytes, IdleBytes uint64
				}
			}
		}
		expectFileResponse(t, f.call("GET", "/instance/storageQuota", admin, "", nil, nil), 0, &data)
		retained := false
		for _, a := range data.Accounts {
			if a.OwnerID == owner && a.Workspace.Enforced && a.Workspace.ActiveBytes == 0 && a.Workspace.IdleBytes > 0 {
				retained = true
			}
		}
		if !retained {
			t.Fatalf("retained storage: %+v", data)
		}
	}
	if os.Getenv("MEDAI_TEST_ISOLATED_NETWORK") == "1" {
		t.Run("Docker init activity", func(t *testing.T) { checkDockerActivity(t, &node, tag) })
		f.testDockerMemberLifecycle(t, admin, image.ID, node.ID)
		if quotaRoot != "" {
			t.Run("legacy migration", func(t *testing.T) { f.checkWorkspaceMigration(t, node.ID, tag) })
		}
	}
}

func (f fileFixture) testDockerMemberLifecycle(t *testing.T, admin string, imageID, nodeID uint) {
	login := f.memberLogin(t)
	owner, token := login(2)
	other, second := login(1)
	for id, count := range map[uint]int{owner: 2, other: 1} {
		limit := map[string]int{"instances": count, "running": count, "cpu": count, "memoryGiB": count, "gpu": 0}
		expectFileResponse(t, f.json("PUT", quotaURL, admin, map[string]any{"ownerId": id, "limit": limit}), 0, nil)
		expectFileResponse(t, f.json("PUT", "/instance/systemDisk", admin, map[string]any{"ownerId": id, "limitGiB": count}), 0, nil)
	}
	samples := map[string]string{"path": "samples"}
	expectFileResponse(t, f.json("POST", datasetScopeFiles("mkdir", "public", ""), admin, samples), 0, nil)
	expectFileResponse(t, f.json("POST", datasetScopeFiles("mkdir", "private", ""), token, samples), 7, nil)
	// Exercise mounts of a retained private directory from before versioning.
	private, err := instance.TransferTarget(t.Context(), "private", owner, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer private.Close()
	if err := private.Create("samples", true); err != nil {
		t.Fatal(err)
	}
	t.Run("concurrent Docker creates", func(t *testing.T) {
		f.checkDockerCreateRace(t, imageID, nodeID, token, second)
	})
	type created struct {
		ID                                      uint
		Name, ContainerName, InitialSshPassword string
	}
	const endpoint = "/instance/createInstance"
	create := func(id uint, actor, password string, refs ...string) created {
		t.Helper()
		body := map[string]any{"name": "member-" + uuid.NewString()[:12], "imageId": imageID, "nodeId": nodeID, "creationRequestId": uuid.NewString(), "specMode": "custom", "customCpuCores": 1, "customMemoryGb": 1, "customSystemDiskGb": 1, "mountedDatasets": refs, "sshPassword": password}
		res := f.json("POST", endpoint, actor, body)
		var result created
		expectFileResponse(t, res, 0, &result)
		name := result.ContainerName
		t.Cleanup(func() {
			if exec.Command("docker", "inspect", name).Run() == nil {
				dockerOutput(t, "rm", "-f", name)
			}
		})
		if result.InitialSshPassword == "" || (password != "" && result.InitialSshPassword != password) || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("invalid initial credential")
		}
		var events struct {
			List []struct {
				ActorID, OwnerID, InstanceID uint
				Result                       string
			}
		}
		audit := f.call("GET", "/hostSystem/audit?action=instance.create&requestId="+res.Header().Get("X-Request-ID"), admin, "", nil, nil)
		expectFileResponse(t, audit, 0, &events)
		if len(events.List) != 1 || events.List[0].ActorID != id || events.List[0].OwnerID != id || events.List[0].InstanceID != result.ID || events.List[0].Result != "success" || strings.Contains(audit.Body.String(), result.InitialSshPassword) {
			t.Fatal("invalid creation audit")
		}
		mounts := f.call("GET", "/hostSystem/audit?action=dataset.mount&requestId="+res.Header().Get("X-Request-ID"), admin, "", nil, nil)
		expectFileResponse(t, mounts, 0, &events)
		if len(events.List) != len(refs) || strings.Contains(mounts.Body.String(), "samples") {
			t.Fatal("incorrect mount count or unredacted dataset name")
		}
		for _, event := range events.List {
			if event.ActorID != id || event.OwnerID != id || event.InstanceID != result.ID || event.Result != "success" {
				t.Fatal("incorrect mount attribution")
			}
		}
		var detail struct{ UserId uint }
		info := f.call("GET", fmt.Sprintf("/instance/findInstance?ID=%d", result.ID), actor, "", nil, nil)
		expectFileResponse(t, info, 0, &detail)
		if detail.UserId != id || strings.Contains(info.Body.String(), result.InitialSshPassword) {
			t.Fatal("unexpected owner or exposed credential")
		}
		if duplicate := f.json("POST", endpoint, actor, body); !strings.Contains(expectFileResponse(t, duplicate, 7, nil), "重复") || strings.Contains(duplicate.Body.String(), result.InitialSshPassword) {
			t.Fatal("duplicate creation")
		}
		if strings.TrimSpace(dockerOutput(t, "inspect", "-f", "{{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}", name)) != "1000000000 1073741824" {
			t.Fatal("incorrect CPU or memory limit")
		}
		return result
	}
	row := create(owner, token, "")
	f.checkProvisionRestart(t, token, row.ID, row.ContainerName, false)
	name := row.ContainerName
	mounted := create(owner, token, "MemberFixture83", "public:samples", "private:samples")
	foreign := map[string]any{"name": "foreign", "creationRequestId": uuid.NewString(), "imageId": imageID, "nodeId": nodeID, "specMode": "custom", "customCpuCores": 1, "customMemoryGb": 1, "customSystemDiskGb": 1, "mountedDatasets": []string{"private:samples"}}
	if msg := expectFileResponse(t, f.json("POST", endpoint, second, foreign), 7, nil); !strings.Contains(msg, "数据集") {
		t.Fatal(msg)
	}
	peer := create(other, second, "", "public:samples")
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/findInstance?ID=%d", row.ID), second, "", nil, nil), 7, nil)
	uid := func(n string) string { return strings.TrimSpace(dockerOutput(t, "exec", n, "id", "-u")) }
	if uid(name) == "0" || uid(peer.ContainerName) == "0" || uid(name) == uid(peer.ContainerName) || uid(name) != uid(mounted.ContainerName) {
		t.Fatal("invalid member identities")
	}
	dockerOutput(t, "exec", mounted.ContainerName, "sh", "-ec", "for d in /datasets/public/samples /datasets/private/samples; do test -d $d; if touch $d/forbidden; then exit 1; fi; done; echo own >/data/own")
	dockerOutput(t, "exec", peer.ContainerName, "sh", "-ec", "test -d /datasets/public/samples; test ! -e /datasets/private/samples; test ! -e /data/own")
	dockerOutput(t, "exec", name, "sh", "-ec", "test ! -e /data/own; test ! -e /datasets/public/samples")
	t.Run("concurrent Docker starts", func(t *testing.T) {
		f.checkDockerStartRace(t, admin, token, owner, nodeID, map[uint]string{
			row.ID: name, mounted.ID: mounted.ContainerName,
		})
	})
	t.Run("personal environment snapshot", func(t *testing.T) {
		f.checkEnvironmentSnapshot(t, admin, token, second, mounted.ID, mounted.ContainerName, mounted.InitialSshPassword, imageID, nodeID)
	})
	expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", peer.ID), second, "", nil, nil), 0, nil)
	dockerOutput(t, "exec", name, "sh", "-ec", "printf retained >/data/member-result")
	t.Run("member workspace writes", func(t *testing.T) {
		f.checkMemberWrites(t, row.ID, owner, name, token)
	})
	for _, action := range []string{"stopInstance", "startContainer", "restartInstance"} {
		expectFileResponse(t, f.call("POST", fmt.Sprintf("/instance/%s?ID=%d", action, row.ID), token, "", nil, nil), 0, nil)
		if action == "stopInstance" {
			expectFileResponse(t, f.json("POST", fmt.Sprintf("/instance/files/create?id=%d", row.ID), token, map[string]string{"path": "while-stopped"}), 0, nil)
		}
		if action == "startContainer" {
			dockerOutput(t, "exec", name, "sh", "-ec", "test -w /data/while-stopped")
		}
	}
	t.Run("member OpenSSH and web terminal", func(t *testing.T) {
		f.checkRemoteShells(t, row.ID, owner, name, token, second)
	})
	// The access-change cases invalidate the original owner session.
	_, token = login(2)
	expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", row.ID), token, "", nil, nil), 0, nil)
	if exec.Command("docker", "inspect", name).Run() == nil {
		t.Fatal("deleted container still exists")
	}
	for _, dir := range f.workDirectories(t, token).Directories {
		if dir.Name == row.Name && dir.IdleSince != nil && len(dir.Instances) == 0 {
			var preview struct{ Content string }
			expectFileResponse(t, f.call("GET", workDirectoryFile(dir.ID, "content", "member-result"), token, "", nil, nil), 0, &preview)
			if preview.Content == "retained" {
				expectFileResponse(t, f.json("DELETE", workDirectoryFile(dir.ID, "delete", ""), token, map[string]string{"path": "while-stopped"}), 0, nil)
				expectFileResponse(t, f.json("POST", workDirectoryFile(dir.ID, "create", ""), token, map[string]string{"path": "idle-file"}), 0, nil)
				expectFileResponse(t, f.call("GET", workDirectoryFile(dir.ID, "content", "idle-file"), token, "", nil, nil), 0, nil)
				t.Run("reuse idle directory", func(t *testing.T) {
					f.testReuseDirectory(t, token, second, nodeID, dir.ID)
				})
				return
			}
		}
	}
	t.Fatal("member cannot read the retained Docker output")
}
