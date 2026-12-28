package instance

import (
	"fmt"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"gorm.io/gorm"
)

// Publications are read-only in the transfer center. They never receive a
// transfer ID or expose a private manifest, source path or review download.
type publicationSummary struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
	Version   string    `json:"version"`
	OwnerID   uint      `json:"ownerId"`
	Owner     string    `json:"owner"`
	UpdatedAt time.Time `json:"updatedAt"`
	State     string    `json:"state"`
	Stage     string    `json:"stage,omitempty"`
	Size      int64     `json:"size"`
	Received  int64     `json:"received"`
	Speed     int64     `json:"speed,omitempty"`
	Message   string    `json:"message,omitempty"`
	Result    string    `json:"result,omitempty"`
}

func (p *publicationSummary) setStatus(id uint, status, reason string, publicID uint) {
	p.ID = fmt.Sprintf("%s-%d", p.Kind, id)
	switch status {
	case "publishing":
		p.Stage, p.Received, p.Speed = filemanager.PublicationStatus(p.Kind, id)
		switch p.Stage {
		case "queued":
			p.State = "waiting"
		case "copying":
			p.State = "running"
		default:
			p.State = "verifying"
		}
		if p.Stage == "registering" || p.Stage == "permissions" {
			p.Received = p.Size
		}
	case "failed":
		p.State, p.Message = "failed", reason
	case "approved", "published", "removed":
		p.State, p.Received = "done", p.Size
		if status == "removed" {
			p.Message = "公开副本已下架"
		} else if publicID != 0 {
			p.Result = fmt.Sprintf("/layout/%ss?versionId=%d", p.Kind, publicID)
		}
	default:
		p.State = "cancelled"
	}
}

func transferPublications(db *gorm.DB, actor uint, admin bool) ([]publicationSummary, error) {
	scoped := func(statuses ...string) *gorm.DB {
		q := db.Where("status IN ?", statuses)
		if !admin {
			q = q.Where("owner_id = ?", actor)
		}
		return q
	}
	var models []modellibrary.Review
	var datasets []model.DatasetReview
	const fields = "id, owner_id, name, status, reason, updated_at"
	if err := scoped("publishing", "failed", "published", "removed", "terminated").
		Select(fields + ", version, size, published_id").Find(&models).Error; err != nil {
		return nil, err
	}
	if err := scoped("publishing", "failed", "approved", "removed", "cancelled").
		Select(fields + ", number, version_id, public_version_id").Find(&datasets).Error; err != nil {
		return nil, err
	}
	rows := make([]publicationSummary, 0, len(models)+len(datasets))
	for _, r := range models {
		p := publicationSummary{Kind: "model", Name: r.Name, Version: r.Version, Size: r.Size, OwnerID: r.OwnerID, UpdatedAt: r.UpdatedAt}
		p.setStatus(r.ID, r.Status, r.Reason, r.PublishedID)
		rows = append(rows, p)
	}
	if len(datasets) > 0 {
		var versions []model.DatasetVersion
		ids := make([]uint, 0, len(datasets))
		for _, r := range datasets {
			ids = append(ids, r.VersionID)
		}
		if err := db.Unscoped().Select("id", "size").Where("id IN ?", ids).Find(&versions).Error; err != nil {
			return nil, err
		}
		sizes := make(map[uint]int64, len(versions))
		for _, v := range versions {
			sizes[v.ID] = v.Size
		}
		for _, r := range datasets {
			p := publicationSummary{Kind: "dataset", Name: r.Name, Version: fmt.Sprintf("v%d", r.Number), Size: sizes[r.VersionID], OwnerID: r.OwnerID, UpdatedAt: r.UpdatedAt}
			p.setStatus(r.ID, r.Status, r.Reason, r.PublicVersionID)
			rows = append(rows, p)
		}
	}
	if admin && len(rows) > 0 {
		var users []system.SysUser
		owners := make(map[uint]string)
		var ids []uint
		for _, p := range rows {
			if _, ok := owners[p.OwnerID]; !ok {
				owners[p.OwnerID] = ""
				ids = append(ids, p.OwnerID)
			}
		}
		if err := db.Select("id", "nick_name", "username").Where("id IN ?", ids).Find(&users).Error; err != nil {
			return nil, err
		}
		for _, u := range users {
			owners[u.ID] = u.NickName
			if u.NickName == "" {
				owners[u.ID] = u.Username
			}
		}
		for i := range rows {
			rows[i].Owner = owners[rows[i].OwnerID]
		}
	}
	return rows, nil
}
