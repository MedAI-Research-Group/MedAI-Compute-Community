package resourceadmin

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	lib "github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
)

// Approval is an admin inbox entry. Review files and decisions stay behind
// the corresponding dataset, model and transfer endpoints.
type Approval struct {
	Kind       string    `json:"kind"`
	ID         uint      `json:"id"`
	ResourceID uint      `json:"resourceId,omitempty"`
	Name       string    `json:"name"`
	Version    string    `json:"version,omitempty"`
	Owner      string    `json:"owner"`
	Status     string    `json:"status"`
	Submitted  time.Time `json:"submitted"`
	ownerID    uint
}

func Approvals(ctx context.Context) ([]Approval, error) {
	db := global.GVA_DB.WithContext(ctx)
	open := []string{"pending", "failed"}
	var datasets []model.DatasetReview
	if db.Select("id", "owner_id", "dataset_id", "name", "number", "status", "created_at").
		Where("status IN ?", open).Find(&datasets).Error != nil {
		return nil, errStore
	}
	var models []lib.Review
	if db.Select("id", "owner_id", "model_id", "name", "version", "status", "created_at").
		Where("status IN ?", open).Find(&models).Error != nil {
		return nil, errStore
	}
	items := []Approval{}
	for _, r := range datasets {
		items = append(items, Approval{Kind: "dataset", ID: r.ID, ResourceID: r.DatasetID, Name: r.Name,
			Version: fmt.Sprintf("v%d", r.Number), ownerID: r.OwnerID, Status: r.Status, Submitted: r.CreatedAt})
	}
	for _, r := range models {
		items = append(items, Approval{Kind: "model", ID: r.ID, ResourceID: r.ModelID, Name: r.Name,
			Version: r.Version, ownerID: r.OwnerID, Status: r.Status, Submitted: r.CreatedAt})
	}
	var jobs []transfer.Record
	if db.Select("id", "owner_id", "summary").Where("state = ?", "pending").Find(&jobs).Error != nil {
		return nil, errStore
	}
	for _, row := range jobs {
		var j transfer.Job
		if row.Summary == "" {
			// Older jobs predate manifest-free summaries.
			legacy, err := transfer.Get(ctx, row.OwnerID, false, row.ID)
			if err != nil {
				return nil, errStore
			}
			if legacy.State != "pending" {
				continue
			}
			j = legacy
		} else if json.Unmarshal([]byte(row.Summary), &j) != nil {
			return nil, errStore
		}
		items = append(items, Approval{Kind: "transfer", ID: row.ID, Name: j.Name,
			Version: j.Version, ownerID: row.OwnerID, Status: "pending", Submitted: j.Submitted})
	}
	if len(items) == 0 {
		return items, nil
	}
	ids := make([]uint, len(items))
	for i, item := range items {
		ids[i] = item.ownerID
	}
	var users []system.SysUser
	if db.Select("id", "username").Where("id IN ?", ids).Find(&users).Error != nil {
		return nil, errStore
	}
	names := make(map[uint]string)
	for _, user := range users {
		names[user.ID] = user.Username
	}
	for i, item := range items {
		items[i].Owner = names[item.ownerID]
		if items[i].Owner == "" {
			items[i].Owner = fmt.Sprintf("账号 #%d", item.ownerID)
		}
	}
	slices.SortStableFunc(items, func(a, b Approval) int { return a.Submitted.Compare(b.Submitted) })
	return items, nil
}
