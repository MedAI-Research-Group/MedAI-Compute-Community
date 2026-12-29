package instance

import (
	"context"
	"errors"
	"os"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"gorm.io/gorm"
)

func quotaEnabled() bool { return os.Getenv("MEDAI_PROJECT_QUOTA") == "1" }

func unlimitedLibrary(kind string) bool {
	return (kind == "private" || kind == "public") && os.Getenv("MEDAI_UNLIMITED_LIBRARIES") == "1"
}

// Remove existing block limits on startup. New accounts and retried writes
// go through the same kernel check before reserving space or writing files.
func SyncLibraryProjects(ctx context.Context) error {
	if !quotaEnabled() || !unlimitedLibrary("public") {
		return nil
	}
	storageMu.Lock()
	defer storageMu.Unlock()
	var owners []uint
	if err := global.GVA_DB.WithContext(ctx).Model(&system.SysUser{}).Pluck("id", &owners).Error; err != nil {
		return err
	}
	root, err := filemanager.OpenWorkspace(storageRoot("public"))
	if err != nil {
		return ErrStorageQuota
	}
	defer root.Close()
	_, result := root.UncappedLibraryUsage(projectID("public", 0), true)
	for _, owner := range owners {
		if _, err := root.UncappedLibraryUsage(projectID("private", owner), true); err != nil {
			result = errors.Join(result, err)
		}
	}
	return result
}

func (u storageUsage) ensureProject(scope *filemanager.Scope, id uint32) (uint64, error) {
	if u.Unlimited {
		return scope.UncappedLibraryUsage(id, true)
	}
	if u.LimitGiB <= 0 {
		return 0, ErrStorageQuota
	}
	actual, used, err := scope.ProjectQuota(id, 0)
	if err != nil || actual != u.LimitGiB {
		_, used, err = scope.ProjectQuota(id, u.LimitGiB)
	}
	return used, err
}

func projectID(kind string, owner uint) uint32 {
	if kind == "public" && owner == 0 {
		return 3000000
	}
	if owner == 0 || owner > maxRuntimeOwner {
		return 0
	}
	switch kind {
	case "workspace":
		return 1000000 + uint32(owner)
	case "private":
		return 2000000 + uint32(owner)
	}
	return 0
}
func storageRoot(kind string) string {
	if kind == "workspace" {
		return configuredWorkspaceRoot()
	}
	return filemanager.DatasetRoot()
}

func applyStorageLimit(db *gorm.DB, l limits, kind string, owner uint, next int64) error {
	ids := []uint{owner}
	if owner == 0 && kind != "public" {
		ids = nil
		if err := db.Model(&system.SysUser{}).Pluck("id", &ids).Error; err != nil {
			return ErrStorageQuota
		}
	}
	root, err := filemanager.OpenWorkspace(storageRoot(kind))
	if err != nil {
		return ErrStorageQuota
	}
	defer root.Close()
	// A default change may span several live projects. Restore previous
	// positive limits if a subsequent update fails. Never clear enforcement.
	previous := map[uint32]int64{}
	for _, id := range ids {
		if owner == 0 && id != 0 && l[kind][id] != 0 {
			continue
		}
		project := projectID(kind, id)
		if old, _, err := root.ProjectQuota(project, 0); err == nil {
			if old == next {
				continue
			}
			previous[project] = old
		}
		if _, _, err := root.ProjectQuota(project, next); err != nil {
			for p, old := range previous {
				if _, _, restoreErr := root.ProjectQuota(p, old); restoreErr != nil {
					return errors.New("部分项目配额回退失败，请核实内核限额后重试")
				}
			}
			return ErrStorageQuota
		}
	}
	return nil
}

// PrepareStorageWrite is the common gate for uploads, new workspaces,
// persistent copies and restorations. Use initialize only on a new empty
// destination under the configured root. Never gate reads or deletions.
func PrepareStorageWrite(ctx context.Context, scope *filemanager.Scope, kind string, owner uint, initialize bool) error {
	storageMu.Lock()
	defer storageMu.Unlock()
	id := projectID(kind, owner)
	if !quotaEnabled() || id == 0 {
		return ErrStorageQuota
	}
	l, err := storageLimits(global.GVA_DB.WithContext(ctx))
	if err != nil {
		return ErrStorageQuota
	}
	usage := l.usage(kind, owner)
	root, err := filemanager.OpenWorkspace(storageRoot(kind))
	if err != nil {
		return ErrStorageQuota
	}
	defer root.Close()
	if !root.SameFilesystem(scope) {
		return ErrStorageQuota
	}
	if kind == "workspace" && initialize {
		// Retained and active roots must all be covered before adding another.
		var dirs []model.WorkDirectory
		if err := global.GVA_DB.WithContext(ctx).Where("owner_id=?", owner).Find(&dirs).Error; err != nil {
			return ErrStorageQuota
		}
		for _, d := range dirs {
			if d.RuntimeID == nil || *d.RuntimeID != runtimeIDBase+int(owner) {
				return ErrStorageQuota
			}
			existing, err := openWorkDirectory(d.Path)
			if err != nil {
				return ErrStorageQuota
			}
			ok := root.SameFilesystem(existing) && existing.BindOwner(*d.RuntimeID) == nil && existing.BindProject(id, false) == nil
			existing.Close()
			if !ok {
				return ErrStorageQuota
			}
		}
	}
	if _, err := usage.ensureProject(scope, id); err != nil {
		return ErrStorageQuota
	}
	if err := scope.BindProject(id, initialize); err != nil {
		if reason, _ := filemanager.StorageFailure(err); reason != "" {
			return err
		}
		return ErrStorageQuota
	}
	return nil
}

// An unconfigured installation retains administrative legacy maintenance.
// Member writes always require a verified filesystem project.
func requireStorage(ctx context.Context, scope *filemanager.Scope, kind string, owner uint, initialize, admin bool) error {
	if admin && !quotaEnabled() && os.Getenv("MEDAI_PROJECT_QUOTA") == "" {
		l, err := storageLimits(global.GVA_DB.WithContext(ctx))
		if err == nil && l.usage(kind, owner).LimitGiB == 0 {
			return nil
		}
	}
	return PrepareStorageWrite(ctx, scope, kind, owner, initialize)
}

func RequireDatasetWrite(ctx context.Context, scope *filemanager.Scope, visibility model.DatasetVisibility, owner uint, admin bool) error {
	if visibility == model.DatasetPublic {
		owner = 0
	}
	return requireStorage(ctx, scope, string(visibility), owner, true, admin)
}

func RequireWorkspaceWrite(ctx context.Context, scope *filemanager.Scope, admin bool) error {
	id := scope.PersonalOwner()
	if !isRuntimeID(id) {
		if admin && id == 0 && !quotaEnabled() {
			return nil
		}
		return ErrStorageQuota
	}
	return requireStorage(ctx, scope, "workspace", uint(id-runtimeIDBase), false, admin)
}

func legacyAdminStorage(ctx context.Context, owner uint) bool {
	if os.Getenv("MEDAI_PROJECT_QUOTA") != "" || owner == 0 {
		return false
	}
	db := global.GVA_DB.WithContext(ctx)
	var account system.SysUser
	if db.Select("authority_id").First(&account, owner).Error != nil || account.AuthorityId != system.MedAIAdminAuthority {
		return false
	}
	l, err := storageLimits(db)
	return err == nil && l.usage("workspace", owner).LimitGiB == 0
}

func prepareNewWorkspace(ctx context.Context, storage *filemanager.WorkspaceStorage, name string, uid int) error {
	if !isRuntimeID(uid) {
		return ErrStorageQuota
	}
	owner := uint(uid - runtimeIDBase)
	if legacyAdminStorage(ctx, owner) {
		return nil
	}
	scope, err := storage.Open(name)
	if err != nil {
		return ErrStorageQuota
	}
	defer scope.Close()
	if scope.BindOwner(uid) != nil {
		return ErrStorageQuota
	}
	return PrepareStorageWrite(ctx, scope, "workspace", owner, true)
}

func RequireInstanceStorage(ctx context.Context, inst model.Instance) error {
	if legacyAdminStorage(ctx, uint(value(inst.UserId))) {
		return nil
	}
	if inst.WorkDirectoryID == nil || value(inst.UserId) <= 0 {
		return ErrStorageQuota
	}
	// Preserve the activity baseline for the final review. Ordinary user
	// accesses still go through OpenWorkDirectory and mark the instance used.
	open := OpenWorkDirectory
	if id, ok := ctx.Value(demandStorageCheck{}).(uint); ok && id == inst.ID {
		open = openWorkDirectoryForCheck
	}
	scope, err := open(ctx, *inst.WorkDirectoryID, uint(*inst.UserId), false)
	if err != nil {
		return ErrStorageQuota
	}
	defer scope.Close()
	return RequireWorkspaceWrite(ctx, scope, false)
}
