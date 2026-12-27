package instance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/audit"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"golang.org/x/sys/unix"
	"gorm.io/gorm"
)

type MigrationRequest struct {
	Directory              uint
	Action, Approve, Image string
	DiskGiB                int64
}

// MigrateWorkspace is exclusively for the offline maintenance binary.
// Lock the trusted parent, never a user-controlled file in a workspace.
func MigrateWorkspace(ctx context.Context, req MigrationRequest) (result string, err error) {
	if req.Directory == 0 || (req.Action != "apply" && req.Action != "rollback") {
		return "", errors.New("invalid_request")
	}
	root, err := os.Open(configuredWorkspaceRoot())
	if err != nil {
		return "", err
	}
	defer root.Close()
	if unix.Flock(int(root.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return "", errors.New("migration_busy")
	}
	event := system.ComputeEvent{Policy: "offline", Action: "migration." + req.Action, Target: fmt.Sprintf("workspace/%d", req.Directory)}
	defer func() {
		event.Result = "success"
		event.Reason = result
		if err != nil {
			event.Result = "failure"
			event.Reason = err.Error()
		}
		if auditErr := audit.RecordSystem(event); auditErr != nil {
			err = errors.Join(err, auditErr)
		}
	}()
	rows, e := PreviewWorkspaceMigration(ctx)
	if e != nil {
		return "", errors.New("inventory_failed")
	}
	for _, r := range rows {
		if r.Directory != req.Directory {
			continue
		}
		event.OwnerID, event.InstanceID = r.Owner, r.Instance

		return switchWorkspace(ctx, root, req, r)
	}
	return "", errors.New("missing_directory")
}

// Retain both sides of the exchange and the original binding. The same
// approval can finish either direction after a crash between rename and commit.
type workspaceMigration struct {
	Directory                uint          `gorm:"primaryKey;autoIncrement:false"`
	Before                   MigrationItem `gorm:"serializer:json;type:text"`
	Image, Replacement, Name string
	DiskGiB                  int64
	Spec                     *model.ResourceSpec `gorm:"serializer:json;type:text"`
}

func switchWorkspace(ctx context.Context, root *os.File, req MigrationRequest, current MigrationItem) (string, error) {
	db := global.GVA_DB.WithContext(ctx)
	apply := req.Action == "apply"
	var j workspaceMigration
	if db.Migrator().HasTable(&j) {
		if err := db.Where("directory=?", req.Directory).Find(&j).Error; err != nil {
			return "", errors.New("journal_failed")
		}
	}
	if current.Reason == "running" {
		return "skipped_running", nil
	}
	if j.Directory == 0 {
		if current.Reason == "already_personal" {
			return current.Reason, nil
		}
		if current.Reason != "" {
			return "", errors.New(current.Reason)
		}
		if !apply || req.Approve != current.Approval {
			return "", errors.New("approval_changed")
		}
		if _, err := os.Lstat(current.Stage); !os.IsNotExist(err) {
			return "", errors.New("stage_conflict")
		}
		j = workspaceMigration{Directory: req.Directory, Before: current, Image: req.Image, DiskGiB: req.DiskGiB}
		if current.Instance != 0 {
			if err := j.planContainer(db); err != nil {
				return "", err
			}
		}
		if db.AutoMigrate(&workspaceMigration{}) != nil || db.Create(&j).Error != nil {
			return "", errors.New("journal_failed")
		}
	}
	r := j.Before
	if req.Approve != r.Approval || r.approval() != r.Approval || r.Directory != current.Directory || r.Node != current.Node || r.Instance != current.Instance ||
		r.Owner != current.Owner || r.Role != current.Role || r.Account != current.Account || r.Target != current.Target || r.Path != current.Path || r.Stage != current.Stage ||
		r.LimitGiB != current.LimitGiB || !current.Enforced || current.Digest != r.Digest || !slices.Equal(current.Resolved, r.Resolved) || !slices.Equal(current.ModelMounts, r.ModelMounts) {
		return "", errors.New("approval_changed")
	}
	switch current.Reason {
	case "", "already_personal", "ownership_conflict", "personal_conflict":
	default:
		return "", errors.New(current.Reason)
	}
	var dir model.WorkDirectory
	if db.First(&dir, r.Directory).Error != nil || dir.RuntimeID != nil && *dir.RuntimeID != r.Target {
		return "", errors.New("association_conflict")
	}
	if current.Personal {
		if current.Container != j.Replacement || !reflect.DeepEqual(current.Spec, j.Spec) || !slices.Equal(current.Mounts, r.Resolved) {
			return "", errors.New("replacement_changed")
		}
	} else if current.Container != r.Container || current.ContainerName != r.ContainerName || !reflect.DeepEqual(current.Spec, r.Spec) || !slices.Equal(current.References, r.References) || !slices.Equal(current.Mounts, r.Mounts) {
		return "", errors.New("registration_changed")
	}
	swapped := current.UID == r.Target
	if apply && req.Image != "" && req.Image != j.Image || apply && req.DiskGiB != 0 && req.DiskGiB != j.DiskGiB {
		return "", errors.New("plan_changed")
	}
	if err := j.exclusiveMounts(ctx); err != nil {
		return "", err
	}
	if swapped {
		if !verifiedCopy(r, r.Path) || !verifiedOriginal(r, r.Stage) {
			return "", errors.New("backup_changed")
		}
	} else {
		if !verifiedOriginal(r, r.Path) {
			return "", errors.New("original_changed")
		}
		if apply && !current.Personal {
			if err := stageTree(r); err != nil {
				if reason, _ := filemanager.StorageFailure(err); reason != "" {
					return "", errors.New(reason)
				}
				return "", errors.New("copy_failed")
			}
		}
		if (apply || current.Personal) && !verifiedCopy(r, r.Stage) {
			return "", errors.New("copy_changed")
		}
	}
	if r.Instance != 0 {
		if err := j.checkContainers(ctx, db, apply); err != nil {
			return "", err
		}
	}
	if swapped == apply && current.Personal == apply {
		return "unchanged", nil
	}
	if !swapped && !verifiedOriginal(r, r.Path) {
		return "", errors.New("original_changed")
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		identity, e := runtimeIdentity(tx, r.Owner)
		if e != nil || identity.AccountUUID != r.Account || identity.UnixID != r.Target || reserveIdentity(tx, identity) != nil {
			return errRuntimeIdentity
		}
		if swapped != apply {
			if unix.Syncfs(int(root.Fd())) != nil || unix.Renameat2(unix.AT_FDCWD, r.Path, unix.AT_FDCWD, r.Stage, unix.RENAME_EXCHANGE) != nil || root.Sync() != nil {
				return errors.New("exchange_failed")
			}
		}
		var runtimeID *int
		if apply {
			runtimeID = &r.Target
		}
		change := tx.Model(&dir).Where("owner_id=? AND path=?", r.Owner, r.Path).Updates(map[string]any{
			"runtime_id": runtimeID, "measured_at": nil, "disk_bytes": nil, "last_success_at": nil, "measurement_error": "",
		})
		if change.Error != nil || change.RowsAffected != 1 {
			return errors.New("directory_changed")
		}
		if r.Instance != 0 {
			inst := model.Instance{ContainerId: &r.Container, ContainerName: &r.ContainerName, ContainerStatus: &r.RecordedState, DatasetMounts: r.Mounts, MountedDatasets: r.References, ProvisionedSpec: r.Spec}
			if apply {
				inst.ContainerId = &j.Replacement
				inst.ContainerName = &j.Name
				status := "created"
				inst.ContainerStatus = &status
				inst.ProvisionedSpec = j.Spec
				inst.DatasetMounts = r.Resolved
				inst.MountedDatasets = nil
				inst.MigratedLegacy = true
				for _, m := range r.Resolved {
					inst.MountedDatasets = append(inst.MountedDatasets, m.Reference)
				}
			}
			update := tx.Model(&model.Instance{}).Where("id=? AND user_id=? AND work_directory_id=? AND container_id=?", r.Instance, r.Owner, r.Directory, current.Container).
				Select("ContainerId", "ContainerName", "ContainerStatus", "DatasetMounts", "MountedDatasets", "ProvisionedSpec", "MigratedLegacy").Updates(&inst)
			if update.Error != nil || update.RowsAffected != 1 {
				return errors.New("instance_changed")
			}
		}
		return nil
	})
	if err != nil {
		return "", errors.New("switch_failed")
	}
	if apply {
		return "applied", nil
	}
	return "rolled_back", nil
}
