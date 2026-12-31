package datasetlibrary

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"gorm.io/gorm"
)

var (
	ErrAccess      = errors.New("无权访问此数据集或版本")
	errUnavailable = errors.New("暂时无法核实数据集信息，请刷新后重试")
)

type Viewer struct {
	ID    uint
	Admin bool
}

type Mount struct {
	ID     uint   `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type Version struct {
	model.DatasetVersion
	InPlace   bool    `json:"inPlace,omitempty"`
	Reference string  `json:"reference"`
	Target    string  `json:"target"`
	Copied    int64   `json:"copied,omitempty"`
	Mounts    []Mount `json:"mounts"`
}

type Entry struct {
	model.Dataset
	OwnerLabel string    `json:"ownerLabel,omitempty"`
	OtherOwner bool      `json:"otherOwner,omitempty"`
	Versions   []Version `json:"versions"`
}

type Quota struct {
	Unlimited   bool   `json:"unlimited,omitempty"`
	ModelUsed   uint64 `json:"modelUsed"`
	DatasetUsed uint64 `json:"datasetUsed"`
	Total       uint64 `json:"total"`
	Used        uint64 `json:"used"`
	Reserved    uint64 `json:"reserved"`
	Remaining   uint64 `json:"remaining"`
	Enforced    bool   `json:"enforced"`
	Reason      string `json:"reason"`
}

type Library struct {
	SSD      *SSDInfo              `json:"ssd,omitempty"`
	Datasets []Entry               `json:"datasets"`
	Reviews  []model.DatasetReview `json:"reviews"`
	Tasks    []Task                `json:"tasks"`
	Quota    Quota                 `json:"quota"`
}

func (v Viewer) manages(d model.Dataset) bool {
	return v.ID != 0 && (d.Visibility == model.DatasetPrivate && d.OwnerID == v.ID ||
		d.Visibility == model.DatasetPublic && d.OwnerID == 0 && v.Admin)
}

func (v Viewer) List(ctx context.Context, visibility model.DatasetVisibility) (Library, error) {
	var out Library
	if v.ID == 0 || (visibility != model.DatasetPrivate && visibility != model.DatasetPublic) {
		return out, ErrAccess
	}
	owner := v.ID
	if visibility == model.DatasetPublic {
		owner = 0
	}
	db := global.GVA_DB.WithContext(ctx)
	out.SSD = ssdInfo(ctx, owner)
	if visibility == model.DatasetPrivate || v.Admin {
		retryCleanup(db, visibility, owner)
	}
	out.Datasets = []Entry{}
	out.Reviews = []model.DatasetReview{}
	// Storage metadata does not grant private file access.
	allPrivate := visibility == model.DatasetPrivate && v.Admin
	catalog := db.Where("visibility = ?", visibility)
	if allPrivate {
		catalog = catalog.Where("owner_id > 0")
	} else {
		catalog = catalog.Where("owner_id = ?", owner)
	}
	catalog = catalog.Session(&gorm.Session{})
	var datasets []model.Dataset
	if catalog.Order("id desc").Find(&datasets).Error != nil {
		return out, errUnavailable
	}
	owners := make(map[uint]uint, len(datasets))
	for _, d := range datasets {
		owners[d.ID] = d.OwnerID
	}
	labels := make(map[uint]string)
	if allPrivate && len(datasets) != 0 {
		var users []system.SysUser
		if db.Select("id", "username").Where("id IN (?)", catalog.Model(&model.Dataset{}).Select("owner_id")).Find(&users).Error != nil {
			return out, errUnavailable
		}
		for _, user := range users {
			labels[user.ID] = user.Username
		}
	}
	var versions []model.DatasetVersion
	if catalog.Omit("Manifest").Order("number desc").Find(&versions).Error != nil {
		return out, errUnavailable
	}
	aliases := make(map[string]string)
	for _, row := range versions {
		if row.InPlacePath != "" && row.Visibility == model.DatasetPublic && row.OwnerID == 0 {
			aliases[row.InPlacePath] = row.Reference()
		}
	}
	mounts, err := v.mounts(db, visibility, aliases)
	if err != nil {
		return out, err
	}
	grouped := make(map[uint][]Version)
	for _, row := range versions {
		if owners[row.DatasetID] != row.OwnerID {
			continue
		}
		if row.OwnerID != owner {
			grouped[row.DatasetID] = append(grouped[row.DatasetID], Version{
				DatasetVersion: model.DatasetVersion{
					Storage: row.Storage, StorageMove: row.StorageMove, StorageError: row.StorageError, ID: row.ID, DatasetID: row.DatasetID, Number: row.Number, Visibility: row.Visibility,
					Size: row.Size, FileCount: row.FileCount, ReadyAt: row.ReadyAt,
				},
				Mounts: append([]Mount{}, mounts[row.Reference()]...), Copied: copied(row),
			})
			continue
		}
		refs := mounts[row.Reference()]
		if refs == nil {
			refs = []Mount{}
		}
		grouped[row.DatasetID] = append(grouped[row.DatasetID], Version{
			DatasetVersion: row, InPlace: row.InPlacePath != "", Reference: row.Reference(), Target: row.Target(), Mounts: refs, Copied: copied(row),
		})
	}
	for _, d := range datasets {
		if vs := grouped[d.ID]; len(vs) > 0 {
			entry := Entry{Dataset: d, Versions: vs}
			if allPrivate {
				entry.OtherOwner = d.OwnerID != v.ID
				entry.OwnerLabel = labels[d.OwnerID]
				if entry.OwnerLabel == "" {
					entry.OwnerLabel = fmt.Sprintf("账号 #%d", d.OwnerID)
				}
			}
			out.Datasets = append(out.Datasets, entry)
		}
	}
	if visibility == model.DatasetPrivate || v.Admin {
		reviewQuery := db.Where("owner_id = ?", v.ID)
		if visibility == model.DatasetPublic {
			reviewQuery = db.Where("status IN ?", openReviews)
		}
		if reviewQuery.Order("id desc").Find(&out.Reviews).Error != nil {
			return out, errUnavailable
		}
	}
	out.Tasks, out.Quota.Reserved, err = v.tasks(db, visibility)
	if err != nil {
		return out, err
	}
	usage, err := instance.LibraryUsage(ctx, visibility, owner)
	if err != nil {
		return out, errUnavailable
	}
	q := &out.Quota
	q.Unlimited = usage.Unlimited
	q.ModelUsed, q.DatasetUsed = usage.ModelUsed, usage.DatasetUsed
	q.Total, q.Used = uint64(usage.LimitGiB)<<30, usage.UsedBytes
	q.Enforced, q.Reason = usage.Enforced, usage.Reason
	if usage.RemainingBytes > q.Reserved {
		q.Remaining = usage.RemainingBytes - q.Reserved
	}
	return out, nil
}

// Administrators can see which instances block a move.
func (v Viewer) mounts(db *gorm.DB, visibility model.DatasetVisibility, aliases map[string]string) (map[string][]Mount, error) {
	q := db.Select("id", "user_id", "name", "container_status", "dataset_mounts").Where("dataset_mounts IS NOT NULL")
	if !v.Admin {
		q = q.Where("user_id = ?", v.ID)
	}
	var instances []model.Instance
	if q.Find(&instances).Error != nil {
		return nil, errUnavailable
	}
	out := make(map[string][]Mount)
	for _, i := range instances {
		m := Mount{ID: i.ID, Name: fmt.Sprintf("实例 #%d", i.ID)}
		if i.Name != nil && *i.Name != "" {
			m.Name = *i.Name
		}
		if i.ContainerStatus != nil {
			m.Status = *i.ContainerStatus
		}
		seen := make(map[string]bool)
		for _, b := range i.DatasetMounts {
			if b.Visibility != visibility {
				continue
			}
			ref := b.Reference
			if b.Version == "" {
				top, _, _ := strings.Cut(strings.TrimPrefix(ref, "public:"), "/")
				ref = aliases[top]
			}
			if ref != "" && !seen[ref] {
				out[ref] = append(out[ref], m)
				seen[ref] = true
			}
			owner := v.ID
			if i.UserId != nil && *i.UserId > 0 {
				owner = uint(*i.UserId)
			}
			ids, err := filemanager.LiveVersions(owner, b, false)
			if err != nil {
				return nil, errUnavailable
			}
			for _, id := range ids {
				key := (model.DatasetVersion{ID: id, Visibility: model.DatasetPrivate}).Reference()
				if !seen[key] {
					out[key] = append(out[key], m)
					seen[key] = true
				}
			}
		}
	}
	return out, nil
}

func (v Viewer) Open(ctx context.Context, visibility model.DatasetVisibility, id, reviewID uint) (*filemanager.Scope, uint, error) {
	if id == 0 || v.ID == 0 {
		return nil, 0, ErrAccess
	}
	db := global.GVA_DB.WithContext(ctx)
	var version model.DatasetVersion
	q := db.Select("id", "owner_id", "visibility", "in_place_path", "storage").Where("visibility = ?", visibility)
	switch {
	case reviewID != 0 && v.Admin && visibility == model.DatasetPrivate:
		var review model.DatasetReview
		if db.Where("version_id = ? AND status = ?", id, "pending").First(&review, reviewID).Error != nil {
			return nil, 0, ErrAccess
		}
		q = q.Where("owner_id = ?", review.OwnerID)
	case reviewID != 0:
		return nil, 0, ErrAccess
	case visibility == model.DatasetPrivate:
		q = q.Where("owner_id = ?", v.ID)
	case visibility == model.DatasetPublic:
		q = q.Where("owner_id = 0")
	default:
		return nil, 0, ErrAccess
	}
	if q.First(&version, id).Error != nil {
		return nil, 0, ErrAccess
	}
	scope, err := filemanager.OpenDatasetStorage(visibility, version.OwnerID, false, version.Storage)
	if err != nil {
		return nil, version.OwnerID, errUnavailable
	}
	defer scope.Close()
	result, err := scope.OpenRegisteredVersion(version)
	if err != nil {
		return nil, version.OwnerID, errUnavailable
	}
	return result, version.OwnerID, nil
}
