package integration

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

func (f fileFixture) testLegacyWorkspaceActivation(t *testing.T) {

	for _, action := range []string{"startInstance", "restartInstance"} {
		route := "/instance/" + action
		if _, err := utils.GetCasbin().AddPolicy("888", route, "POST"); err != nil {
			t.Fatal(err)
		}
		msg := expectFileResponse(t, f.call("POST", fmt.Sprintf("%s?ID=%d", route, f.id), f.admin, "", nil, nil), 7, nil)
		if !strings.Contains(msg, "迁移") {
			t.Fatal(msg)
		}
	}
}

func (f fileFixture) testWorkspaceMigrationPreview(t *testing.T) {

	node := computenode.ComputeNode{DockerAddress: ptr("unix:///var/run/docker.sock"), UseTls: ptr(false)}
	if err := f.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	t.Setenv("EVAL_WORKSPACE_ROOT", t.TempDir())
	t.Setenv("MEDAI_PROJECT_QUOTA", "0")
	sub := "pulse:fixture"
	account := system.SysUser{Username: "legacy", AuthorityId: 9001, ExternalSub: &sub, UUID: uuid.New()}
	if err := f.db.Create(&account).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	path := filepath.Join(os.Getenv("EVAL_WORKSPACE_ROOT"), "medai-tianqi-idle")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "result"), []byte("retained"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := instance.WorkDirectory{Name: "idle", OwnerID: &account.ID, NodeID: node.ID, IdleSince: &now, Path: path}
	if err := f.db.Create(&dir).Error; err != nil {
		t.Fatal(err)
	}
	preview := func() service.MigrationItem {
		rows, err := service.PreviewWorkspaceMigration(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.Directory == dir.ID {
				return r
			}
		}
		t.Fatalf("missing idle workspace: %+v", rows)
		return service.MigrationItem{}
	}
	row := preview()
	if row.Role != 9001 || row.Owner != account.ID || row.Instance != 0 || row.UID != os.Getuid() || row.Target != 1000000+int(account.ID) || row.Bytes == 0 || row.Digest == "" || row.Enforced || row.Reason != "quota_unverified" {
		t.Fatalf("%+v", row)
	}
	if err := f.db.Model(&account).Update("uuid", uuid.New()).Error; err != nil {
		t.Fatal(err)
	}
	if rotated := preview(); rotated.Account != row.Account || rotated.Digest != row.Digest {
		t.Fatal(rotated)
	}
	if _, err := service.MigrateWorkspace(context.Background(), service.MigrationRequest{Directory: dir.ID, Approve: row.Approval, Action: "apply"}); err == nil || !strings.Contains(err.Error(), "quota_unverified") {
		t.Fatalf("unverified quota: %v", err)
	}
	var audit struct {
		List []struct{ Result, Reason string }
	}
	expectFileResponse(t, f.call("GET", "/hostSystem/audit?action=migration.apply", f.admin, "", nil, nil), 0, &audit)
	if len(audit.List) != 1 || audit.List[0].Result != "failure" || audit.List[0].Reason != "quota_unverified" {
		t.Fatal(audit)
	}
	if err := os.Link(filepath.Join(path, "result"), filepath.Join(filepath.Dir(path), "alias")); err != nil {
		t.Fatal(err)
	}
	if conflict := preview(); conflict.Reason != "unsafe_files" {
		t.Fatal(conflict)
	}
	if err := os.Remove(filepath.Join(filepath.Dir(path), "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", filepath.Join(path, "outside")); err != nil {
		t.Fatal(err)
	}
	if conflict := preview(); conflict.Reason != "unsafe_files" {
		t.Fatal(conflict)
	}
	if err := os.Remove(filepath.Join(path, "outside")); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&dir).Update("idle_since", nil).Error; err != nil {
		t.Fatal(err)
	}
	inst := instance.Instance{UserId: ptr(int64(account.ID)), NodeId: ptr(int64(node.ID)), WorkDirectoryID: &dir.ID, ContainerStatus: ptr("running")}
	if err := f.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	running := preview()
	if running.Reason != "running" || running.Digest != "" {
		t.Fatal(running)
	}
	if status, err := service.MigrateWorkspace(context.Background(), service.MigrationRequest{Directory: dir.ID, Approve: row.Approval, Action: "apply"}); err != nil || status != "skipped_running" {
		t.Fatal(status, err)
	}
	if err := f.db.Model(&inst).Update("user_id", 1).Error; err != nil {
		t.Fatal(err)
	}
	if conflict := preview(); conflict.Reason != "association_conflict" {
		t.Fatal(conflict)
	}
	if scope, err := service.OpenWorkDirectory(t.Context(), dir.ID, account.ID, false); err == nil {
		scope.Close()
		t.Fatal("conflicting registration granted member access")
	}
	if err := f.db.Model(&dir).Update("owner_id", nil).Error; err != nil {
		t.Fatal(err)
	}
	if unknown := preview(); unknown.Reason != "unknown_owner" {
		t.Fatal(unknown)
	}
}

// Only called in the isolated XFS + Docker runner after ordinary lifecycle tests.
func (f fileFixture) checkWorkspaceMigration(t *testing.T, node uint, tag string) {
	ctx := context.Background()
	owner, token := f.tokenFor(t, 9001)
	_, other := f.tokenFor(t, 9001)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(service.SetStorageLimit(ctx, "workspace", owner, ptr(int64(1))))
	must(service.SetSystemDiskLimit(ctx, owner, ptr(int64(2))))
	root := os.Getenv("EVAL_WORKSPACE_ROOT")
	ds := filepath.Join(os.Getenv("EVAL_DATASETS_ROOT"), "legacy-input")
	must(os.Mkdir(ds, 0755))
	must(os.WriteFile(filepath.Join(ds, "input"), []byte("sample"), 0644))
	image := strings.TrimSpace(dockerOutput(t, "image", "inspect", "--format", "{{.Id}}", tag))
	for _, idle := range []bool{false, true} {
		name := "medai-tianqi-old-" + uuid.NewString()
		path := filepath.Join(root, name)
		must(os.Mkdir(path, 0700))
		must(os.WriteFile(filepath.Join(path, "result"), []byte("retained"), 0600))
		dir := instance.WorkDirectory{Name: name, Path: path, OwnerID: &owner, NodeID: node}
		if idle {
			dir.IdleSince = ptr(time.Now())
		}
		must(f.db.Create(&dir).Error)
		req := service.MigrationRequest{Directory: dir.ID, Action: "apply"}
		if !idle {
			id := strings.TrimSpace(dockerOutput(t, "create", "--name", name, "-v", path+":/data", "-v", ds+":/datasets/legacy-input:ro", tag))
			t.Cleanup(func() { dockerOutput(t, "rm", "-f", id) })
			inst := instance.Instance{Name: &name, NodeId: ptr(int64(node)), UserId: ptr(int64(owner)), WorkDirectoryID: &dir.ID, ContainerName: &name, ContainerId: &id, ContainerStatus: ptr("created"), MountedDatasets: []string{"legacy-input"}, ProvisionedSpec: &instance.ResourceSpec{CpuCores: 1, MemoryGb: 1}}
			must(f.db.Create(&inst).Error)
			req.Image = image
			req.DiskGiB = 1
		}
		preview := func() service.MigrationItem {
			rows, e := service.PreviewWorkspaceMigration(ctx)
			must(e)
			for _, r := range rows {
				if r.Directory == dir.ID {
					return r
				}
			}
			t.Fatal("missing directory")
			return service.MigrationItem{}
		}
		before := preview()
		if before.Reason != "" || !before.Enforced {
			t.Fatalf("%+v", before)
		}
		req.Approve = before.Approval
		run := func(action, want string) {
			t.Helper()
			req.Action = action
			got, e := service.MigrateWorkspace(ctx, req)
			must(e)
			if got != want {
				t.Fatalf("%s got %s", action, got)
			}
		}
		run("apply", "applied")
		after := preview()
		if after.Digest != before.Digest || after.Reason != "already_personal" || after.ProjectBytes < 4096 || after.UID != 1000000+int(owner) || after.Instance != before.Instance || after.Role != 9001 {
			t.Fatalf("%+v", after)
		}
		run("apply", "unchanged")
		if preview().ProjectBytes != after.ProjectBytes {
			t.Fatal("duplicate charge")
		}
		if !idle {
			t.Cleanup(func() { dockerOutput(t, "rm", "-f", after.Container) })
			if after.Container == before.Container || after.State != "created" || len(after.Mounts) != 1 || after.Mounts[0].Visibility != instance.DatasetLegacy {
				t.Fatal(after)
			}
		}
		expectFileResponse(t, f.call("GET", workDirectoryFile(dir.ID, "content", "result"), other, "", nil, nil), 7, nil)
		expectFileResponse(t, f.json("POST", workDirectoryFile(dir.ID, "create", ""), token, map[string]string{"path": "denied"}), 7, nil)
		// Reproduce interruption after rename and before the rollback transaction.
		must(unix.Renameat2(unix.AT_FDCWD, path, unix.AT_FDCWD, before.Stage, unix.RENAME_EXCHANGE))
		run("rollback", "rolled_back")
		run("rollback", "unchanged")
		restored := preview()
		if restored.UID != before.UID || restored.Digest != before.Digest || restored.Container != before.Container || restored.Personal {
			t.Fatal(restored)
		}
		run("apply", "applied")
		run("rollback", "rolled_back")
	}
}
