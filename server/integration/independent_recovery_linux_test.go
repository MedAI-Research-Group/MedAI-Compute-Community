package integration

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/initialize"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"golang.org/x/sys/unix"
)

func recoveryOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Every phase boots a separate process, including the permissions cache.
func TestIndependentRecovery(t *testing.T) {
	phase := os.Getenv("MEDAI_RECOVERY_PHASE")
	if phase == "" {
		root := t.TempDir()
		recoveryOK(t, os.Mkdir(filepath.Join(root, "backup"), 0700))
		for _, step := range []string{"save", "restore", "rollback"} {
			live := filepath.Join(root, "live")
			recoveryOK(t, os.Mkdir(live, 0700))
			c := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestIndependentRecovery$", "-test.v")
			c.Dir = root
			c.Env = append(os.Environ(), "MEDAI_RECOVERY_PHASE="+step, "MEDAI_PROJECT_QUOTA=0")
			out, err := c.CombinedOutput()
			t.Logf("%s: %s", step, out)
			recoveryOK(t, err)
			recoveryOK(t, os.RemoveAll(live))
		}
		return
	}
	root, err := os.Getwd()
	recoveryOK(t, err)
	real := os.Getenv("MEDAI_PROJECT_QUOTA") == "1"
	if real && (!strings.HasPrefix(root, "/tmp/medai-docker.") || !strings.HasSuffix(root, "/recovery") || os.Getenv("MEDAI_TEST_ISOLATED_NETWORK") != "1" || os.Getenv("MEDAI_TEST_SYSTEM_DISK") != "supported") {
		t.Fatal("requires isolated recovery runner")
	}
	entries, err := os.ReadDir("live")
	recoveryOK(t, err)
	if len(entries) != 0 {
		t.Fatal("restore target must be empty")
	}
	var manifest recoveryManifest
	work := filepath.Join(root, "live", "work")
	datasets := filepath.Join(root, "live", "datasets")
	t.Setenv("EVAL_WORKSPACE_ROOT", work)
	t.Setenv("EVAL_DATASETS_ROOT", datasets)
	gin.SetMode(gin.TestMode)
	global.GVA_LOG = zap.NewNop()
	global.GVA_CONFIG.JWT.SigningKey = "independent-synthetic-recovery"
	global.GVA_CONFIG.JWT.ExpiresTime = "2h"
	global.GVA_CONFIG.JWT.BufferTime = "10m"
	global.GVA_CONFIG.System.RouterPrefix = "/api"
	initialize.OtherInit()
	save := phase == "save"
	if !save {
		if phase != "restore" && phase != "rollback" {
			t.Fatal(phase)
		}
		data, err := os.ReadFile("backup/manifest.json")
		recoveryOK(t, err)
		recoveryOK(t, json.Unmarshal(data, &manifest))
		if !real {
			manifest.checkArchives(t)
		}
		if real {
			manifest.projects(t)
		}
		runRehearsalCommand(t, "", "tar", "--numeric-owner", "--acls", "--xattrs", "-xpf", "backup/files.tar", "-C", "live")
		runRehearsalCommand(t, "", "tar", "-xf", "backup/db.tar", "-C", "live")
	}
	db, closeDB := openRehearsalDatabase(t, "live")
	if save {
		initialize.RegisterTables()
		recoveryOK(t, db.Create(&[]system.SysBaseMenu{{Name: "dashboard"}, {Name: "instance"}}).Error)
	} else if phase == "restore" {
		migrateRehearsalDatabase(t, t.Context())
	}
	f := fileFixture{router: initialize.Routers(), db: db}
	recoveryOK(t, initialize.EnsureMedAIReadOnlyRoles())
	login := f.memberLogin(t)
	a, alice := login(1)
	b, bob := login(2)
	legacy := system.SysUser{Username: "historical", AuthorityId: 9001, UUID: uuid.New()}
	if save {
		recoveryOK(t, db.Create(&legacy).Error)
		manifest = recoveryManifest{Alice: a, Bob: b, Legacy: legacy.ID}
		if real {
			manifest.projects(t)
		}
		writeRehearsalFile(t, filepath.Join(datasets, "legacy-input", "sample.txt"), "legacy")
		node := computenode.ComputeNode{DockerAddress: ptr("unix:///var/run/docker.sock"), UseTls: ptr(false)}
		recoveryOK(t, db.Create(&node).Error)
		for _, key := range []string{"attached", "idle", "conflict"} {
			name := "medai-tianqi-" + key
			path := filepath.Join(work, name)
			writeRehearsalFile(t, filepath.Join(path, "result.txt"), key)
			dir := instance.WorkDirectory{Name: key, Path: path, NodeID: node.ID, OwnerID: &legacy.ID}
			if real {
				recoveryOK(t, os.Chown(path, 42000, 42000))
				recoveryOK(t, os.Chown(filepath.Join(path, "result.txt"), 42000, 42000))
			}
			if key == "idle" {
				dir.IdleSince = ptr(time.Now())
			}
			if key == "conflict" {
				dir.OwnerID = &a
			}
			recoveryOK(t, db.Create(&dir).Error)
			if key == "idle" {
				continue
			}
			row := instance.Instance{Name: &name, ContainerName: &name, NodeId: ptr(int64(node.ID)), UserId: ptr(int64(legacy.ID)), ContainerStatus: ptr("exited"), WorkDirectoryID: &dir.ID, MountedDatasets: []string{"legacy-input"}, ProvisionedSpec: &instance.ResourceSpec{CpuCores: 1, MemoryGb: 1}}
			if key == "attached" {
				manifest.Attached = dir.ID
				if real {
					row.ContainerId = ptr(manifest.backupContainer(t, path, datasets))
				}
			}
			if key == "conflict" {
				row.UserId = ptr(int64(b))
			}
			recoveryOK(t, db.Create(&row).Error)
			if key == "attached" {
				manifest.Instance = row.ID
			}
		}
		writeRehearsalFile(t, filepath.Join(datasets, collectionDirectory, "public", "input", "sample.txt"), "public")
		writeRehearsalFile(t, filepath.Join(datasets, collectionDirectory, "private", fmt.Sprint(a), "input", "sample.txt"), "private")
		recoveryOK(t, service.SetStorageLimit(t.Context(), "workspace", legacy.ID, ptr(int64(1))))
		recoveryOK(t, service.SetSystemDiskLimit(t.Context(), legacy.ID, ptr(int64(2))))
		if real {
			uid := 1000000 + int(legacy.ID)
			path := filepath.Join(work, "medai-tianqi-personal")
			writeRehearsalFile(t, filepath.Join(path, "result.txt"), "personal")
			recoveryOK(t, os.Chown(path, uid, uid))
			recoveryOK(t, os.Chown(filepath.Join(path, "result.txt"), uid, uid))
			recoveryOK(t, db.Create(&instance.RuntimeIdentity{OwnerID: legacy.ID, AccountUUID: legacy.UUID.String(), UnixID: uid}).Error)
			recoveryOK(t, db.Create(&instance.WorkDirectory{Name: "personal", Path: path, NodeID: node.ID, OwnerID: &legacy.ID, IdleSince: ptr(time.Now()), RuntimeID: &uid}).Error)
			// Keep the collection roots private. Only the mounted dataset gets a reader ACL.
			for _, path := range []string{filepath.Join(datasets, "legacy-input"), filepath.Join(datasets, collectionDirectory, "public", "input"), filepath.Join(datasets, collectionDirectory, "private", fmt.Sprint(a), "input")} {
				setReaderACL(t, path, 5)
				setReaderACL(t, filepath.Join(path, "sample.txt"), 4)
			}
			recoveryOK(t, service.SetStorageLimit(t.Context(), "private", a, ptr(int64(1))))
			recoveryOK(t, service.SetStorageLimit(t.Context(), "public", 0, ptr(int64(1))))
		}
		if !real {
			manifest.seedTraining(t, f, work, node.ID)
		}
		data, err := json.Marshal(manifest)
		recoveryOK(t, err)
		recoveryOK(t, os.WriteFile("backup/manifest.json", data, 0600))
		closeDB()
		runRehearsalCommand(t, "", "tar", "--numeric-owner", "--acls", "--xattrs", "-cf", "backup/files.tar", "-C", "live", "work", "datasets")
		runRehearsalCommand(t, "", "tar", "-cf", "backup/db.tar", "-C", "live", "data")
		if !real {
			manifest.sealArchives(t)
		}
		return
	}
	recoveryOK(t, db.First(&legacy, "username = ?", "historical").Error)
	if a != manifest.Alice || b != manifest.Bob || legacy.ID != manifest.Legacy || legacy.AuthorityId != 9001 {
		t.Fatal("account mismatch")
	}
	if real {
		manifest.restoreContainer(t, f, work, datasets)
	}
	token, _, err := utils.LoginToken(&legacy)
	recoveryOK(t, err)
	dirs, err := service.ListWorkDirectories(t.Context(), 0, true)
	recoveryOK(t, err)
	want := 4
	if !real {
		manifest.checkTraining(t, f, alice, bob, work, phase)
	}
	if len(dirs.Directories) != want {
		t.Fatal(dirs)
	}
	for _, d := range dirs.Directories {
		if !real && d.Name == "training" {
			continue
		}
		url := workDirectoryFile(d.ID, "content", "result.txt")
		for _, actor := range []string{alice, bob} {
			expectFileResponse(t, f.call("GET", url, actor, "", nil, nil), 7, nil)
		}
		if d.Name == "conflict" {
			continue
		}
		if d.OwnerID == nil || *d.OwnerID != legacy.ID || (d.IdleSince != nil) != (d.Name != "attached") || (len(d.Instances) == 1) != (d.Name == "attached") {
			t.Fatal(d)
		}
		if d.Name == "attached" && (d.ID != manifest.Attached || d.Instances[0].ID != manifest.Instance) {
			t.Fatal(d)
		}
		var result struct {
			Content  string
			Writable bool
		}
		expectFileResponse(t, f.call("GET", url, token, "", nil, nil), 0, &result)
		if result.Content != d.Name || result.Writable {
			t.Fatal(result)
		}
		expectFileResponse(t, f.json("POST", workDirectoryFile(d.ID, "create", ""), token, map[string]string{"path": "denied"}), 7, nil)
	}
	for _, visibility := range []string{"public", "private"} {
		for _, actor := range []string{alice, bob} {
			var result struct {
				Content  string
				Writable bool
			}
			code := 0
			if actor == bob && visibility == "private" {
				code = 7
			}
			res := f.call("GET", datasetScopeFiles("content", visibility, "input/sample.txt"), actor, "", nil, nil)
			if code != 0 {
				expectFileResponse(t, res, code, nil)
				continue
			}
			expectFileResponse(t, res, code, &result)
			if result.Content != visibility || visibility == "public" && result.Writable {
				t.Fatal(result)
			}
		}
	}
	for _, name := range []string{"attached", "idle", "conflict"} {
		path := filepath.Join(work, "medai-tianqi-"+name, "result.txt")
		var stat unix.Stat_t
		recoveryOK(t, unix.Stat(path, &stat))
		uid, gid := os.Getuid(), os.Getgid()
		if real {
			uid, gid = 42000, 42000
		}
		if int(stat.Uid) != uid || int(stat.Gid) != gid || stat.Mode&0777 != 0600 {
			t.Fatal(stat)
		}
		content, err := os.ReadFile(path)
		recoveryOK(t, err)
		if string(content) != name {
			t.Fatal(name)
		}
	}
	rows, err := service.PreviewWorkspaceMigration(t.Context())
	recoveryOK(t, err)
	if len(rows) != want {
		t.Fatal(rows)
	}
	for _, r := range rows {
		if r.Path == filepath.Join(work, "medai-tianqi-conflict") {
			if r.Owner != a {
				t.Fatal(r)
			}
			if r.Reason != "association_conflict" {
				t.Fatal(r)
			}
			if _, err := service.MigrateWorkspace(t.Context(), service.MigrationRequest{Directory: r.Directory, Action: "apply", Approve: r.Approval}); err == nil || err.Error() != "association_conflict" {
				t.Fatal(err)
			}
		}
	}
	if real {
		manifest.upgrade(t, f, rows, token, alice)
	}
}

type recoveryManifest struct {
	Training                               trainingBaseline
	Alice, Bob, Legacy, Attached, Instance uint
	Image, Container                       string
}

// Recreate accounting before extracting any children. tar does not carry project IDs.
func (m recoveryManifest) projects(t *testing.T) {
	for path, id := range map[string]uint{
		"live/work/medai-tianqi-personal":                                          1000000 + m.Legacy,
		"live/datasets/" + collectionDirectory + "/public":                         3000000,
		"live/datasets/" + collectionDirectory + "/private/" + fmt.Sprint(m.Alice): 2000000 + m.Alice,
	} {
		recoveryOK(t, os.MkdirAll(path, 0700))
		abs, err := filepath.Abs(path)
		recoveryOK(t, err)
		s, err := filemanager.OpenWorkspace(abs)
		recoveryOK(t, err)
		recoveryOK(t, s.BindProject(uint32(id), true))
		_, _, err = s.ProjectQuota(uint32(id), 1)
		s.Close()
		recoveryOK(t, err)
	}
}

// Linux POSIX ACL v2: owner rw[x], named reader group, mask, no other access.
func setReaderACL(t *testing.T, path string, read uint16) {
	acl := binary.LittleEndian.AppendUint32(nil, 2)
	for _, e := range []struct {
		tag, perm uint16
		id        uint32
	}{
		{1, read | 2, ^uint32(0)}, {4, 0, ^uint32(0)}, {8, read, 999999}, {16, read, ^uint32(0)}, {32, 0, ^uint32(0)},
	} {
		acl = binary.LittleEndian.AppendUint16(acl, e.tag)
		acl = binary.LittleEndian.AppendUint16(acl, e.perm)
		acl = binary.LittleEndian.AppendUint32(acl, e.id)
	}
	recoveryOK(t, unix.Setxattr(path, "system.posix_acl_access", acl, 0))
	if read == 5 {
		recoveryOK(t, unix.Setxattr(path, "system.posix_acl_default", acl, 0))
	}
}

func recoveryContainer(t *testing.T, image, path, datasets string) string {
	return strings.TrimSpace(dockerOutput(t, "create", "--network", "none", "--name", "medai-tianqi-attached", "--user", "42000:42000", "-v", path+":/data", "-v", filepath.Join(datasets, "legacy-input")+":/datasets/legacy-input:ro", image))
}

func (m *recoveryManifest) backupContainer(t *testing.T, path, datasets string) string {
	m.Container = recoveryContainer(t, os.Getenv("MEDAI_TEST_SSH_DOCKER_IMAGE"), path, datasets)
	dockerOutput(t, "start", m.Container)
	dockerOutput(t, "stop", "-t", "1", m.Container)
	if strings.TrimSpace(dockerOutput(t, "inspect", "-f", "{{.State.Status}}", m.Container)) != "exited" {
		t.Fatal("expected a stopped source container")
	}
	writeRehearsalFile(t, "live/layer-marker", "layer")
	recoveryOK(t, os.Chmod("live/layer-marker", 0644))
	dockerOutput(t, "cp", "live/layer-marker", m.Container+":/layer-marker")
	m.Image = strings.TrimSpace(dockerOutput(t, "commit", m.Container))
	dockerOutput(t, "save", "-o", "backup/image.tar", m.Image)
	dockerOutput(t, "rm", m.Container)
	dockerOutput(t, "image", "rm", m.Image)
	return m.Container
}

func (m recoveryManifest) restoreContainer(t *testing.T, f fileFixture, work, datasets string) {
	dockerOutput(t, "load", "-i", "backup/image.tar")
	t.Cleanup(func() { dockerOutput(t, "image", "rm", m.Image) })
	id := recoveryContainer(t, m.Image, filepath.Join(work, "medai-tianqi-attached"), datasets)
	t.Cleanup(func() { dockerOutput(t, "rm", "-f", id) })
	result := f.db.Model(&instance.Instance{}).Where("id=? AND container_id=?", m.Instance, m.Container).Updates(map[string]any{"container_id": id, "container_status": "created"})
	if result.Error != nil || result.RowsAffected != 1 || id == m.Container {
		t.Fatal("unexpected old binding", result.Error)
	}
}

func (m recoveryManifest) upgrade(t *testing.T, f fileFixture, rows []service.MigrationItem, legacy, other string) {
	ctx := t.Context()
	preview := func(id uint) service.MigrationItem {
		items, err := service.PreviewWorkspaceMigration(ctx)
		recoveryOK(t, err)
		for _, item := range items {
			if item.Directory == id {
				return item
			}
		}
		t.Fatal("missing directory")
		return service.MigrationItem{}
	}
	uid := 1000000 + int(m.Legacy)
	for _, before := range rows {
		if before.Owner != m.Legacy {
			continue
		}
		if before.Personal {
			if before.Reason != "already_personal" || before.UID != uid || before.GID != uid || before.ProjectBytes < 4096 {
				t.Fatal(before)
			}
			continue
		}
		before = preview(before.Directory)
		if before.Reason != "" || before.UID != 42000 || before.GID != 42000 || before.LimitGiB != 1 || !before.Enforced {
			t.Fatal(before)
		}
		req := service.MigrationRequest{Directory: before.Directory, Approve: before.Approval}
		if before.Instance != 0 {
			req.Image = m.Image
			req.DiskGiB = 1
		}
		run := func(action, want string) {
			t.Helper()
			req.Action = action
			got, err := service.MigrateWorkspace(ctx, req)
			recoveryOK(t, err)
			if got != want {
				t.Fatal(action, got)
			}
		}
		run("apply", "applied")
		after := preview(before.Directory)
		if after.Instance != before.Instance || after.UID != uid || after.GID != uid || after.Digest != before.Digest || after.Reason != "already_personal" || after.ProjectBytes <= before.ProjectBytes {
			t.Fatal(after)
		}
		if before.Instance != 0 {
			t.Cleanup(func() { dockerOutput(t, "rm", "-f", after.Container) })
			if len(after.Mounts) != 1 || after.Mounts[0].Visibility != instance.DatasetLegacy || after.Mounts[0].Reference != "legacy-input" {
				t.Fatal(after)
			}
		}
		run("apply", "unchanged")
		// Crash after exchanging both trees but before committing the rollback.
		recoveryOK(t, unix.Renameat2(unix.AT_FDCWD, before.Path, unix.AT_FDCWD, before.Stage, unix.RENAME_EXCHANGE))
		run("rollback", "rolled_back")
		run("rollback", "unchanged")
		restored := preview(before.Directory)
		if restored.UID != 42000 || restored.GID != 42000 || restored.Digest != before.Digest || restored.Container != before.Container || restored.ProjectBytes != after.ProjectBytes {
			t.Fatal(restored)
		}
		run("apply", "applied")
		if current := preview(before.Directory); current.ProjectBytes != after.ProjectBytes || current.Container != after.Container || current.Digest != before.Digest {
			t.Fatal("retry double charged")
		}
		expectFileResponse(t, f.call("GET", workDirectoryFile(before.Directory, "content", "result.txt"), other, "", nil, nil), 7, nil)
		expectFileResponse(t, f.json("POST", workDirectoryFile(before.Directory, "create", ""), legacy, map[string]string{"path": "denied"}), 7, nil)
	}
	report, err := service.StorageQuotaReport(ctx, m.Legacy, false)
	recoveryOK(t, err)
	usage := report.Accounts[0].Workspace
	if !usage.Enforced || usage.Unknown || usage.ActiveBytes < 4096 || usage.IdleBytes < 8192 || usage.UsedBytes != usage.ActiveBytes+usage.IdleBytes || usage.LimitGiB != 1 {
		t.Fatal(usage)
	}
	owner, err := service.StorageQuotaReport(ctx, m.Alice, false)
	recoveryOK(t, err)
	private := owner.Accounts[0].Private
	if !private.Enforced || !owner.Public.Enforced || private.UsedBytes < 4096 || owner.Public.UsedBytes < 4096 {
		t.Fatal(owner)
	}
	t.Logf("workspace %+v private %+v public %+v", usage, private, owner.Public)
	// Only start the replacement once rollback and retry have been verified.
	id := preview(m.Attached).Container
	dockerOutput(t, "start", id)
	dockerOutput(t, "exec", id, "sh", "-ec", `test "$(cat /layer-marker)" = layer
test "$(cat /data/result.txt)" = attached
test "$(cat /datasets/legacy-input/sample.txt)" = legacy
if touch /datasets/legacy-input/new; then exit 1; fi
echo resumed >/data/resumed`)
	work := os.Getenv("EVAL_WORKSPACE_ROOT")
	datasets := os.Getenv("EVAL_DATASETS_ROOT")
	dockerOutput(t, "run", "--rm", "--network", "none", "--user", fmt.Sprintf("%d:%d", 1000000+m.Alice, 1000000+m.Alice), "--group-add", "999999", "--entrypoint", "sh",
		"-v", filepath.Join(datasets, collectionDirectory, "public", "input")+":/public:ro",
		"-v", filepath.Join(work, "medai-tianqi-attached")+":/data",
		"-v", filepath.Join(datasets, collectionDirectory, "private", fmt.Sprint(m.Alice), "input")+":/private:ro",
		m.Image, "-ec", `test "$(cat /private/sample.txt)" = private
test "$(cat /public/sample.txt)" = public
if cat /data/result.txt || touch /data/other || touch /private/new || touch /public/new; then exit 1; fi`)
}
