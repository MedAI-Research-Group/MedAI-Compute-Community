package integration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/initialize"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	instanceService "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestComputeBackupAndUpgrade(t *testing.T) {
	ctx := t.Context()
	sandbox, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	deploy := prepareBackupRehearsal(t, sandbox)
	install := filepath.Join(sandbox, "install")
	workspaceRoot, datasetRoot := filepath.Join(sandbox, "workspaces"), filepath.Join(sandbox, "datasets")
	t.Setenv("EVAL_WORKSPACE_ROOT", workspaceRoot)
	t.Setenv("EVAL_DATASETS_ROOT", datasetRoot)
	previousDB, previousLog := global.GVA_DB, global.GVA_LOG
	previousDisableMigration := global.GVA_CONFIG.System.DisableAutoMigrate
	t.Cleanup(func() {
		global.GVA_DB, global.GVA_LOG = previousDB, previousLog
		global.GVA_CONFIG.System.DisableAutoMigrate = previousDisableMigration
	})
	global.GVA_LOG = zap.NewNop()
	global.GVA_CONFIG.System.DisableAutoMigrate = false

	const activeName = "medai-tianqi-active-fixture"
	const idleName = "medai-tianqi-retained-fixture"
	const scopedName = "medai-tianqi-scoped-fixture"
	for _, name := range []string{activeName, idleName, scopedName} {
		writeRehearsalFile(t, filepath.Join(workspaceRoot, name, "output.txt"), name)
	}
	legacyDatasets := []instance.DatasetMount{{
		Reference: "ECG/demo",
		Source:    filepath.Join(datasetRoot, "ECG", "demo"),
		Target:    "/datasets/ECG/demo",
	}}
	writeRehearsalFile(t, filepath.Join(legacyDatasets[0].Source, "sample.txt"), legacyDatasets[0].Reference)

	db, closeDB := openRehearsalDatabase(t, install)
	initialize.RegisterTables()
	const ownerPassword = "synthetic-rehearsal-password"
	originalOwner := system.SysUser{
		Username: "original-owner", AuthorityId: system.MedAILegacyAuthority,
		ExternalSub: ptr("pulse:original-owner"), UUID: uuid.New(),
		NickName: "Original Owner", Email: "owner@example.test", Password: utils.BcryptHash(ownerPassword),
	}
	assignedOwner := system.SysUser{Username: "assigned-owner", AuthorityId: system.MedAIReadOnlyAuthority}
	node := computenode.ComputeNode{DockerAddress: ptr("unix:///var/run/docker.sock")}
	for _, row := range []any{&originalOwner, &assignedOwner, &node} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	limit := instance.ComputeAmounts{Instances: 5, Running: 3, CPU: 12, MemoryGiB: 48, GPU: 2}
	if err := instanceService.SetComputeQuota(ctx, originalOwner.ID, &limit); err != nil {
		t.Fatal(err)
	}
	checkOriginalOwner := func() {
		t.Helper()
		var owner system.SysUser
		if err := db.First(&owner, originalOwner.ID).Error; err != nil {
			t.Fatal(err)
		}
		if owner.ExternalSub == nil || *owner.ExternalSub != *originalOwner.ExternalSub ||
			owner.UUID != originalOwner.UUID || owner.Username != originalOwner.Username ||
			owner.NickName != originalOwner.NickName || owner.Email != originalOwner.Email ||
			owner.AuthorityId != originalOwner.AuthorityId || owner.Enable != originalOwner.Enable {
			t.Fatalf("identity changed for original owner %d", originalOwner.ID)
		}
		if owner.Password != originalOwner.Password || !utils.BcryptCheck(ownerPassword, owner.Password) {
			t.Fatalf("password hash changed or invalid for original owner %d", originalOwner.ID)
		}
		var quota instance.ComputeQuota
		if err := db.First(&quota, "owner_id = ?", originalOwner.ID).Error; err != nil {
			t.Fatal(err)
		}
		if quota.ComputeAmounts != limit {
			t.Fatalf("original owner quota changed: got %+v, want %+v", quota.ComputeAmounts, limit)
		}
	}
	active := instance.Instance{
		Name: ptr("active workspace"), NodeId: ptr(int64(node.ID)), UserId: ptr(int64(originalOwner.ID)),
		ContainerName: ptr(activeName), ContainerId: ptr("synthetic-container-id"), ContainerStatus: ptr("running"),
		MountedDatasets: []string{legacyDatasets[0].Reference},
	}
	idle := instance.Instance{
		Name: ptr("retained workspace"), NodeId: active.NodeId, UserId: active.UserId,
		ContainerName: ptr(idleName), ContainerStatus: ptr("exited"),
	}
	if err := db.Create(&[]*instance.Instance{&active, &idle}).Error; err != nil {
		t.Fatal(err)
	}
	// Recreate the schema before work directories were tracked separately.
	for _, statement := range []string{
		"DROP TABLE work_directory_copies",
		"DROP TABLE work_directories",
		"DROP INDEX idx_instance_work_directory_id",
		"ALTER TABLE instance DROP COLUMN work_directory_id",
		"ALTER TABLE instance DROP COLUMN dataset_mounts",
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	closeDB()

	legacyArchive := deploy()
	movedData := filepath.Join(sandbox, "unrestored-data")
	if err := os.Rename(filepath.Join(install, "data"), movedData); err != nil {
		t.Fatal(err)
	}
	runRehearsalCommand(t, "", "tar", "-xzf", legacyArchive, "-C", install, "data")
	db, closeDB = openRehearsalDatabase(t, install)
	if db.Migrator().HasColumn(instance.Instance{}, "work_directory_id") ||
		db.Migrator().HasColumn(instance.Instance{}, "dataset_mounts") ||
		db.Migrator().HasTable(instance.WorkDirectory{}) {
		t.Fatal("the archive did not restore the legacy schema")
	}
	migrateRehearsalDatabase(t, ctx)
	checkOriginalOwner()

	loadInstance := func(id uint) instance.Instance {
		t.Helper()
		var row instance.Instance
		if err := db.First(&row, id).Error; err != nil {
			t.Fatal(err)
		}
		if row.WorkDirectoryID == nil {
			t.Fatalf("instance %d has no workspace association", id)
		}
		return row
	}
	active = loadInstance(active.ID)
	idle = loadInstance(idle.ID)
	checkRehearsalDatasets(t, active, legacyDatasets, true)
	checkRehearsalOutput(t, ctx, *active.WorkDirectoryID, originalOwner.ID, activeName)
	checkRehearsalOutput(t, ctx, *idle.WorkDirectoryID, originalOwner.ID, idleName)

	idleDirectoryID := *idle.WorkDirectoryID
	if err := instanceService.AssignWorkDirectory(ctx, idleDirectoryID, assignedOwner.ID); err != nil {
		t.Fatal(err)
	}
	service := instanceService.InstanceService{}
	if err := service.DeleteInstance(ctx, fmt.Sprint(idle.ID), originalOwner.ID, false); err != nil {
		t.Fatal(err)
	}

	scopedDatasets := []instance.DatasetMount{
		{
			Reference: "private:ECG/demo", Visibility: instance.DatasetPrivate,
			Source: filepath.Join(datasetRoot, ".medai-dataset-collections", "private", fmt.Sprint(assignedOwner.ID), "ECG", "demo"),
			Target: "/datasets/private/ECG/demo",
		},
		{
			Reference: "public:ECG/demo", Visibility: instance.DatasetPublic,
			Source: filepath.Join(datasetRoot, ".medai-dataset-collections", "public", "ECG", "demo"),
			Target: "/datasets/public/ECG/demo",
		},
	}
	weight := seedMountedWeight(t, db, assignedOwner.ID, 12341, 812341, "backup-weight")
	scoped := instance.Instance{
		ModelMounts: []instance.DatasetMount{weight},
		Name:        ptr("scoped workspace"), NodeId: active.NodeId, UserId: ptr(int64(assignedOwner.ID)),
		ContainerName: ptr(scopedName), ContainerId: ptr("synthetic-scoped-container-id"), ContainerStatus: ptr("running"),
	}
	for _, mount := range scopedDatasets {
		scoped.MountedDatasets = append(scoped.MountedDatasets, mount.Reference)
		writeRehearsalFile(t, filepath.Join(mount.Source, "sample.txt"), mount.Reference)
	}
	if err := filemanager.WithDatasetDirectories(assignedOwner.ID, false, scoped.MountedDatasets, func(mounts []instance.DatasetMount) error {
		scoped.DatasetMounts = mounts
		return db.Create(&scoped).Error
	}); err != nil {
		t.Fatal(err)
	}
	if err := instanceService.RegisterWorkDirectories(ctx); err != nil {
		t.Fatal(err)
	}
	scoped = loadInstance(scoped.ID)
	closeDB()

	currentArchive := deploy()
	listing := runRehearsalCommand(t, "", "tar", "-tzf", currentArchive)
	if !slices.Contains(strings.Fields(listing), "data/platform.db") ||
		strings.Contains(listing, "output.txt") || strings.Contains(listing, "sample.txt") || strings.Contains(listing, "weight.pt") {
		t.Fatalf("unexpected release backup contents:\n%s", listing)
	}
	// Restore external storage independently at its original paths.
	payloadArchive := filepath.Join(sandbox, "storage.tar.gz")
	runRehearsalCommand(t, "", "tar", "-czf", payloadArchive, "-C", sandbox, "datasets", "workspaces")
	for _, path := range []string{datasetRoot, workspaceRoot} {
		if err := os.Rename(path, path+"-unrestored"); err != nil {
			t.Fatal(err)
		}
	}
	restored := t.TempDir()
	runRehearsalCommand(t, "", "tar", "-xzf", currentArchive, "-C", restored, "data")
	db, _ = openRehearsalDatabase(t, restored)
	migrateRehearsalDatabase(t, ctx)
	checkOriginalOwner()
	if err := rehearsalOutputError(ctx, idleDirectoryID, assignedOwner.ID); !errors.Is(err, instanceService.ErrWorkDirectoryUnavailable) {
		t.Fatalf("restored record must wait for external storage: %v", err)
	}
	runRehearsalCommand(t, "", "tar", "-xzf", payloadArchive, "-C", sandbox)

	for _, fixture := range []struct {
		row         instance.Instance
		mounts      []instance.DatasetMount
		allowLegacy bool
	}{{active, legacyDatasets, true}, {scoped, scopedDatasets, false}} {
		row := loadInstance(fixture.row.ID)
		if *row.WorkDirectoryID != *fixture.row.WorkDirectoryID ||
			row.ContainerId == nil || *row.ContainerId != *fixture.row.ContainerId ||
			row.ContainerName == nil || *row.ContainerName != *fixture.row.ContainerName ||
			row.UserId == nil || *row.UserId != *fixture.row.UserId {
			t.Fatalf("container identity or workspace association changed: %+v", row)
		}
		checkRehearsalDatasets(t, row, fixture.mounts, fixture.allowLegacy)
		if row.ID == scoped.ID {
			resolved, err := modellibrary.ResolveMounts(db, assignedOwner.ID, []uint{812341})
			if err != nil || !slices.Equal(row.ModelMounts, resolved) || len(resolved) != 1 || resolved[0].Source != weight.Source {
				t.Fatalf("model binding lost after restore: %+v %v", row.ModelMounts, err)
			}
		}
	}

	expected := map[uint]struct {
		owner       system.SysUser
		storageName string
		instanceID  uint
	}{
		idleDirectoryID:         {assignedOwner, idleName, 0},
		*active.WorkDirectoryID: {originalOwner, activeName, active.ID},
		*scoped.WorkDirectoryID: {assignedOwner, scopedName, scoped.ID},
	}
	directories, err := instanceService.ListWorkDirectories(ctx, 0, true)
	if err != nil || len(directories.Directories) != len(expected) {
		t.Fatalf("expected two attached directories and one retained directory: %+v (%v)", directories, err)
	}
	for _, dir := range directories.Directories {
		want, ok := expected[dir.ID]
		if !ok || dir.Path != filepath.Join(workspaceRoot, want.storageName) ||
			dir.OwnerID == nil || *dir.OwnerID != want.owner.ID || dir.OwnerName != want.owner.Username {
			t.Fatalf("restored directory or owner changed: %+v", dir)
		}
		if want.instanceID == 0 {
			if !dir.OwnerAssigned || dir.IdleSince == nil || len(dir.Instances) != 0 {
				t.Fatalf("retained metadata changed: %+v", dir)
			}
		} else if dir.IdleSince != nil || len(dir.Instances) != 1 || dir.Instances[0].ID != want.instanceID {
			t.Fatalf("attached metadata changed: %+v", dir)
		}
		checkRehearsalOutput(t, ctx, dir.ID, want.owner.ID, want.storageName)
	}
	if err := rehearsalOutputError(ctx, idleDirectoryID, originalOwner.ID); !errors.Is(err, instanceService.ErrWorkDirectoryAccess) {
		t.Fatalf("previous owner could access the restored retained directory: %v", err)
	}
}

func prepareBackupRehearsal(t *testing.T, sandbox string) func() string {
	t.Helper()
	source, err := os.ReadFile(filepath.Join("..", "..", "scripts", "deploy-medai-tianqi.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// Redirect every privileged path before invoking the real release script.
	script := string(source)
	for _, replacement := range [][2]string{
		{"if (( EUID != 0 )); then", `if [[ -z "${MEDAI_TEST_SANDBOX:-}" ]]; then`},
		{"root=/data/medai-tianqi\n", `root="$MEDAI_TEST_SANDBOX/install"` + "\n"},
		{"backups=/data/medai-tianqi-backups", `backups="$MEDAI_TEST_SANDBOX/backups"`},
		{`dataset_root=${EVAL_DATASETS_ROOT:-/data/datasets}`, `dataset_root=${EVAL_DATASETS_ROOT:?}`},
		{"exec 9>/run/lock/medai-tianqi-deploy.lock", `exec 9>"$MEDAI_TEST_SANDBOX/deploy.lock"`},
	} {
		if strings.Count(script, replacement[0]) != 1 {
			t.Fatalf("could not redirect release script entry %q", replacement[0])
		}
		script = strings.Replace(script, replacement[0], replacement[1], 1)
	}
	if strings.Contains(script, "/data/") || strings.Contains(script, "/run/lock") {
		t.Fatal("the redirected script still references a production path")
	}
	writeRehearsalFile(t, filepath.Join(sandbox, "deploy.sh"), script)
	bin := filepath.Join(sandbox, "test-bin")
	for name, body := range map[string]string{
		"systemctl": `case "$*" in
  "is-active --quiet medai-tianqi"|"stop medai-tianqi"|"start medai-tianqi") exit 0 ;;
esac
exit 2
`,
		"curl": `[[ "${!#}" == http://127.0.0.1:18880/health ]]
`,
		"runuser": `case "$1 $2 $3 $4" in
  "-u medai-tianqi -- test"|"-u dataset-operator -- test") shift 3; exec "$@" ;;
esac
exit 2
`,
	} {
		path := filepath.Join(bin, name)
		writeRehearsalFile(t, path, "#!/usr/bin/env bash\n"+body)
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MEDAI_DATASET_ADMIN", "dataset-operator")
	t.Setenv("MEDAI_TEST_SANDBOX", sandbox)

	for prefix, revision := range map[string]string{"install": "a", "release": "b"} {
		dir := filepath.Join(sandbox, prefix)
		server := "server"
		if prefix == "install" {
			server = "bin/server"
		}
		writeRehearsalFile(t, filepath.Join(dir, server), "synthetic server "+revision)
		writeRehearsalFile(t, filepath.Join(dir, "web", "index.html"), "synthetic web "+revision)
		writeRehearsalFile(t, filepath.Join(dir, "source.tar.gz"), "synthetic source "+revision)
		writeRehearsalFile(t, filepath.Join(dir, "REVISION"), strings.Repeat(revision, 40)+"\n")
		if err := os.Chmod(filepath.Join(dir, server), 0700); err != nil {
			t.Fatal(err)
		}
	}
	release := filepath.Join(sandbox, "release.tar.gz")
	runRehearsalCommand(t, filepath.Join(sandbox, "release"), "bash", "-euo", "pipefail", "-c", `
find REVISION server source.tar.gz web -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum >SHA256SUMS
tar -czf "$1" REVISION SHA256SUMS server source.tar.gz web
`, "build-fixture", release)

	return func() string {
		t.Helper()
		output := runRehearsalCommand(t, "", "bash", filepath.Join(sandbox, "deploy.sh"), release)
		_, archive, ok := strings.Cut(strings.TrimSpace(output), "\nBackup: ")
		if !ok || !strings.HasPrefix(archive, filepath.Join(sandbox, "backups")+string(os.PathSeparator)) {
			t.Fatalf("release script did not create a sandbox backup: %s", output)
		}
		return archive
	}
}

func openRehearsalDatabase(t *testing.T, install string) (*gorm.DB, func()) {
	t.Helper()
	dir := filepath.Join(install, "data")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "platform.db")), &gorm.Config{
		Logger: logger.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	global.GVA_DB = db
	return db, func() {
		t.Helper()
		if err := sqlDB.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func migrateRehearsalDatabase(t *testing.T, ctx context.Context) {
	t.Helper()
	var integrity string
	if err := global.GVA_DB.Raw("PRAGMA integrity_check").Scan(&integrity).Error; err != nil || integrity != "ok" {
		t.Fatalf("restored SQLite integrity check: %q (%v)", integrity, err)
	}
	for range 2 {
		initialize.RegisterTables()
		if err := instanceService.RegisterWorkDirectories(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func checkRehearsalDatasets(t *testing.T, row instance.Instance, want []instance.DatasetMount, allowLegacy bool) {
	t.Helper()
	if row.UserId == nil {
		t.Fatalf("instance %d has no owner", row.ID)
	}
	if (!allowLegacy || len(row.DatasetMounts) != 0) && !slices.Equal(row.DatasetMounts, want) {
		t.Fatalf("stored dataset bindings changed: %+v", row.DatasetMounts)
	}
	err := filemanager.WithDatasetDirectories(uint(*row.UserId), allowLegacy, row.MountedDatasets, func(mounts []instance.DatasetMount) error {
		if !slices.Equal(mounts, want) {
			return fmt.Errorf("unexpected restored dataset bindings: %+v", mounts)
		}
		for _, mount := range mounts {
			data, err := os.ReadFile(filepath.Join(mount.Source, "sample.txt"))
			if err != nil || string(data) != mount.Reference {
				return fmt.Errorf("dataset %s restored as %q (%v)", mount.Reference, data, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func rehearsalOutputError(ctx context.Context, directoryID, ownerID uint) error {
	scope, err := instanceService.OpenWorkDirectory(ctx, directoryID, ownerID, false)
	if scope != nil {
		scope.Close()
	}
	return err
}

func checkRehearsalOutput(t *testing.T, ctx context.Context, directoryID, ownerID uint, want string) {
	t.Helper()
	scope, err := instanceService.OpenWorkDirectory(ctx, directoryID, ownerID, false)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	content, err := scope.Read("output.txt", "", false)
	if err != nil || content.Text != want {
		t.Fatalf("unexpected workspace output: %q (%v)", content.Text, err)
	}
}

func writeRehearsalFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func runRehearsalCommand(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	command := exec.CommandContext(t.Context(), name, args...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %q: %v\n%s", name, args, err, output)
	}
	return string(output)
}
