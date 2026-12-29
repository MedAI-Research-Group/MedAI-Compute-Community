package instance

import (
	"context"
	"errors"
	"os"
	"sync"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var storageMu sync.Mutex
var ErrStorageQuota = errors.New("存储硬配额未生效，请联系管理员核实存储配置或迁移原目录")

type limits map[string]map[uint]int64

func storageLimits(db *gorm.DB) (limits, error) {
	l := limits{"workspace": {}, "private": {}, "public": {}}
	var rows []model.StorageLimit
	if err := db.Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		if l[r.Kind] == nil || r.LimitGiB <= 0 || r.LimitGiB > 1<<22 {
			return nil, ErrStorageQuota
		}
		l[r.Kind][r.OwnerID] = r.LimitGiB
	}
	return l, nil
}

func SetStorageLimit(ctx context.Context, kind string, owner uint, limit *int64) error {
	if unlimitedLibrary(kind) {
		return errors.New("资源库不设固定上限，无需设置个人或默认额度")
	}
	storageMu.Lock()
	defer storageMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	if kind != "workspace" && kind != "private" && kind != "public" || kind == "public" && owner != 0 || owner > maxRuntimeOwner || owner != 0 && db.Select("id").First(&system.SysUser{}, owner).Error != nil {
		return errors.New("存储类型或账号无效")
	}
	current, err := storageLimits(db)
	if err != nil {
		return err
	}
	if limit == nil && (owner == 0 || current[kind][0] == 0) {
		return errors.New("请先配置默认额度")
	}
	if limit != nil && (*limit < 1 || *limit > 1<<22) {
		return errors.New("请输入 1 至 4194304 之间的整数 GiB")
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var err error
		if limit == nil {
			err = tx.Where("kind=? AND owner_id=?", kind, owner).Delete(&model.StorageLimit{}).Error
		} else {
			err = tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "kind"}, {Name: "owner_id"}}, DoUpdates: clause.AssignmentColumns([]string{"limit_gib"})}).Create(&model.StorageLimit{Kind: kind, OwnerID: owner, LimitGiB: *limit}).Error
		}
		if err != nil {
			return errors.New("无法保存存储上限")
		}
		if quotaEnabled() {
			next := current[kind][0]
			if limit != nil {
				next = *limit
			}
			return applyStorageLimit(tx, current, kind, owner, next)
		}
		return nil
	})
}

type storageUsage struct {
	Unlimited      bool   `json:"unlimited,omitempty"`
	UsedBytes      uint64 `json:"usedBytes"`
	ActiveBytes    uint64 `json:"activeBytes"`
	IdleBytes      uint64 `json:"idleBytes"`
	RemainingBytes uint64 `json:"remainingBytes"`
	Unknown        bool   `json:"unknown"`
	LimitGiB       int64  `json:"limitGiB"`
	Override       bool   `json:"override"`
	Enforced       bool   `json:"enforced"`
	Reason         string `json:"reason"`
}

// Directory scans explain the breakdown only. Project counters include
// in-flight copies and unlinked files still held open by processes.
func (u *storageUsage) measure(ctx context.Context, kind string, owner uint, dirs []model.WorkDirectory) {
	id := projectID(kind, owner)
	verified := true
	var dataset *filemanager.Scope
	if kind == "workspace" {
		for _, d := range dirs {
			s, err := openWorkDirectory(d.Path)
			if err != nil {
				u.Unknown = true
				verified = false
				continue
			}
			if d.RuntimeID == nil || *d.RuntimeID != runtimeIDBase+int(owner) || s.BindOwner(*d.RuntimeID) != nil || s.BindProject(id, false) != nil {
				verified = false
			}
			usage, err := s.Usage(ctx)
			s.Close()
			if err != nil {
				u.Unknown = true
				continue
			}
			if d.IdleSince == nil {
				u.ActiveBytes += usage.DiskBytes
			} else {
				u.IdleBytes += usage.DiskBytes
			}
		}
		u.UsedBytes = u.ActiveBytes + u.IdleBytes
	} else {
		s, err := filemanager.OpenDatasets(model.DatasetVisibility(kind), owner, false)
		if err == nil {
			dataset = s
			defer dataset.Close()
			verified = s.BindProject(id, false) == nil
		} else if !errors.Is(err, os.ErrNotExist) {
			u.Unknown = true
			verified = false
		}
	}
	switch {
	case !quotaEnabled():
		u.Reason = "未启用 MEDAI_PROJECT_QUOTA，自助写入已关闭"
	case u.LimitGiB == 0 && !u.Unlimited:
		u.Reason = "管理员尚未配置上限"
	case !verified:
		u.Reason = "存在未迁移或无法核实的目录"
	default:
		root, err := filemanager.OpenWorkspace(storageRoot(kind))
		if err != nil {
			u.Reason = "存储根目录不可用"
			break
		}
		defer root.Close()
		if dataset != nil && !root.SameFilesystem(dataset) {
			u.Reason = "数据集与配额根目录不在同一文件系统"
			break
		}
		var actual int64
		var used uint64
		if u.Unlimited {
			used, err = root.UncappedLibraryUsage(id, false)
		} else {
			actual, used, err = root.ProjectQuota(id, 0)
		}
		if err != nil || actual != u.LimitGiB {
			u.Reason = "无法核实项目配额执行状态或内核上限与配置不一致"
			break
		}
		u.UsedBytes = used
		u.Enforced = true
		u.Reason = ""
	}
	// Datasets have no active/idle breakdown. Walk only unmetered libraries.
	if dataset != nil && !u.Enforced {
		var roots map[string]filemanager.Usage
		if kind == "public" {
			var versions []model.DatasetVersion
			if err := global.GVA_DB.WithContext(ctx).Select("in_place_path", "in_place_disk_bytes", "size").
				Where("visibility = ? AND owner_id = 0 AND in_place_path <> '' AND in_place_disk_bytes > 0", kind).
				Find(&versions).Error; err == nil {
				roots = make(map[string]filemanager.Usage, len(versions))
				for _, v := range versions {
					roots[v.InPlacePath] = filemanager.Usage{Bytes: uint64(v.Size), DiskBytes: v.InPlaceDiskBytes}
				}
			}
		}
		usage, err := dataset.UsageWithReadOnlyRoots(ctx, roots)
		u.Unknown = err != nil
		u.UsedBytes = usage.DiskBytes
	}
	if maxBytes := uint64(u.LimitGiB) << 30; maxBytes > u.UsedBytes {
		u.RemainingBytes = maxBytes - u.UsedBytes
	}
}

type storageAccount struct {
	OwnerID   uint         `json:"ownerId"`
	Username  string       `json:"username"`
	Workspace storageUsage `json:"workspace"`
	Private   storageUsage `json:"private"`
}
type storageReport struct {
	Accounts []storageAccount `json:"accounts"`
	Public   storageUsage     `json:"public"`
	Defaults map[string]int64 `json:"defaults"`
}

func (l limits) usage(kind string, id uint) storageUsage {
	if unlimitedLibrary(kind) {
		return storageUsage{Unlimited: true, Reason: ErrStorageQuota.Error()}
	}
	limit, ok := l[kind][id]
	if !ok {
		limit = l[kind][0]
	}
	return storageUsage{LimitGiB: limit, Override: ok && id != 0, Reason: ErrStorageQuota.Error()}
}
func StorageQuotaReport(ctx context.Context, id uint, admin bool) (storageReport, error) {
	db := global.GVA_DB.WithContext(ctx)
	var report storageReport
	l, err := storageLimits(db)
	if err != nil {
		return report, err
	}
	report.Public = l.usage("public", 0)
	report.Public.measure(ctx, "public", 0, nil)
	report.Defaults = map[string]int64{"workspace": l["workspace"][0], "private": l.usage("private", 0).LimitGiB}
	var users []system.SysUser
	query := db.Select("id", "username").Order("id")
	if !admin {
		query = query.Where("id=?", id)
	}
	if err := query.Find(&users).Error; err != nil {
		return report, err
	}
	var dirs []model.WorkDirectory
	dirQuery := db.Model(&model.WorkDirectory{})
	if !admin {
		dirQuery = dirQuery.Where("owner_id=?", id)
	}
	if err := dirQuery.Find(&dirs).Error; err != nil {
		return report, err
	}
	byOwner := map[uint][]model.WorkDirectory{}
	for _, dir := range dirs {
		owner := value(dir.OwnerID)
		byOwner[owner] = append(byOwner[owner], dir)
	}
	for _, u := range users {
		a := storageAccount{u.ID, u.Username, l.usage("workspace", u.ID), l.usage("private", u.ID)}
		a.Workspace.measure(ctx, "workspace", u.ID, byOwner[u.ID])
		a.Private.measure(ctx, "private", u.ID, nil)
		report.Accounts = append(report.Accounts, a)
	}
	return report, nil
}
