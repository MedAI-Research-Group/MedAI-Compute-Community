package instance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
)

type GrantTarget struct {
	ID              uint                `json:"id"`
	Name            *string             `json:"name"`
	ProvisionedSpec *model.ResourceSpec `json:"spec" gorm:"type:text;serializer:json"`
}

type GrantReport struct {
	Reviewers []model.GPUGrantReviewer `json:"reviewers,omitempty"`
	Admin     bool                     `json:"admin"`
	Actor     uint                     `json:"actor"`
	Rows      []model.GPUGrant         `json:"rows"`
	Targets   []GrantTarget            `json:"targets"`
	Events    []model.GPUGrantEvent    `json:"events,omitempty"`
	Defaults  *GPUDefaults             `json:"defaults,omitempty"`
	Accounts  []quotaAccount           `json:"accounts,omitempty"`
	Hours     map[uint]float64         `json:"hours,omitempty"`
}

func GPUGrantReport(ctx context.Context, actor uint, admin bool) (GrantReport, error) {
	db := global.GVA_DB.WithContext(ctx)
	report := GrantReport{Actor: actor, Admin: admin}
	if err := grantIdentity(db, actor, admin); err != nil {
		return report, err
	}
	q := db.Order("id DESC")
	var members []uint
	if admin {
		if err := db.Order("teacher_id, member_id").Find(&report.Reviewers).Error; err != nil {
			return report, err
		}
	} else {
		var ids []uint
		if err := db.Model(&model.GPUGrantReviewer{}).Where("teacher_id = ? AND member_id <> ?", actor, actor).Pluck("member_id", &ids).Error; err != nil {
			return report, err
		}
		for _, id := range ids {
			if grantIdentity(db, id, false) == nil {
				members = append(members, id)
			}
		}
		q = q.Where("owner_id IN ?", append(members, actor))
	}
	if err := q.Find(&report.Rows).Error; err != nil {
		return report, err
	}
	if err := db.Model(&model.Instance{}).Select("id", "name", "provisioned_spec").Where("user_id = ?", actor).Find(&report.Targets).Error; err != nil {
		return report, err
	}
	if admin {
		defaults, err := PreviewGPUDefaults(db)
		if err != nil {
			return report, err
		}
		report.Defaults = &defaults
		if err = db.Where("grant_id > 0").Order("id DESC").Find(&report.Events).Error; err != nil {
			return report, err
		}
		quota, err := ComputeQuotaReport(ctx, 0)
		if err != nil {
			return report, err
		}
		report.Accounts = quota.Accounts
	} else if len(members) > 0 {
		seen := map[uint]bool{}
		for _, row := range report.Rows {
			if row.OwnerID == actor || seen[row.OwnerID] {
				continue
			}
			seen[row.OwnerID] = true
			quota, err := ComputeQuotaReport(ctx, row.OwnerID)
			if err != nil {
				return report, err
			}
			report.Accounts = append(report.Accounts, quota.Accounts...)
		}
	}
	// Approval exposes only aggregate card-hours, never detailed usage reports.
	if admin || len(members) > 0 {
		now := time.Now().UTC()
		from := now.AddDate(0, 0, -30)
		var allocations []model.GPUAllocation
		usage := db.Where("started_at < ? AND (released_at IS NULL OR released_at > ?)", now, from)
		if !admin {
			usage = usage.Where("owner_id IN ?", members)
		}
		if err := usage.Find(&allocations).Error; err == nil {
			report.Hours = map[uint]float64{}
			for _, a := range allocations {
				report.Hours[a.OwnerID] += allocationHours(a, from, now)
			}
		}
	}
	return report, nil
}

func UpdateGPUGrant(ctx context.Context, actor uint, admin bool, req GrantRequest) (uint, error) {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	if req.Action == "defaults" {
		if !admin {
			return 0, errors.New("仅管理员可启用默认配置")
		}
		storageMu.Lock()
		defer storageMu.Unlock()
		return 0, db.Transaction(func(tx *gorm.DB) error {
			if err := grantIdentity(tx, actor, admin); err != nil {
				return err
			}
			current, err := storageLimits(tx)
			if err != nil {
				return err
			}
			if err = SaveGPUDefaults(tx, actor, req.Preview, req.WorkspaceGiB); err != nil {
				return err
			}
			if quotaEnabled() {
				for _, d := range []struct {
					kind string
					next int64
				}{{"private", 100}, {"workspace", req.WorkspaceGiB}} {
					if unlimitedLibrary(d.kind) || current[d.kind][0] == d.next {
						continue
					}
					if err = applyStorageLimit(tx, current, d.kind, 0, d.next); err != nil {
						if d.kind == "workspace" && !unlimitedLibrary("private") && current["private"][0] > 0 && current["private"][0] != 100 {
							if restore := applyStorageLimit(tx, current, "private", 0, current["private"][0]); restore != nil {
								return errors.Join(err, restore)
							}
						}
						return err
					}
				}
			}
			return nil
		})
	}
	g, err := ChangeGPUGrant(db, actor, admin, req)
	return g.ID, err
}

// Notification keys survive retries. Admission always evaluates the time
// window directly, even when the periodic worker has been offline.
func ProcessGPUGrants(ctx context.Context) error {
	db := global.GVA_DB.WithContext(ctx)
	var events []model.GPUGrantEvent
	if err := db.Where("delivered = ? AND action IN ?", false, []string{"approve", "reject", "revoke"}).Order("id").Find(&events).Error; err != nil {
		return err
	}
	var failures error
	for _, e := range events {
		var g model.GPUGrant
		if err := db.First(&g, e.GrantID).Error; err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		label := map[string]string{"approve": "已批准", "reject": "已驳回", "revoke": "已撤销"}[e.Action]
		err := Notify(ctx, g.OwnerID, "approval", fmt.Sprintf("gpu-grant-event-%d", e.ID), fmt.Sprintf("多卡申请 #%d %s，%s", g.ID, label, e.Reason))
		if err == nil {
			err = db.Model(&e).Update("delivered", true).Error
		}
		failures = errors.Join(failures, err)
	}
	now := time.Now().UTC()
	var grants []model.GPUGrant
	if err := db.Where("status = ? AND reminded = ? AND ends_at <= ? AND starts_at <= ?", "approved", false, now.Add(time.Hour), now).Find(&grants).Error; err != nil {
		return errors.Join(failures, err)
	}
	for _, g := range grants {
		msg := fmt.Sprintf("多卡授权 #%d 将于 %s 到期，现有训练可继续，新增申请恢复原额度", g.ID, g.EndsAt.Format(time.RFC3339))
		if !g.EndsAt.After(now) {
			msg = fmt.Sprintf("多卡授权 #%d 已到期，新增申请恢复原额度", g.ID)
		}
		err := Notify(ctx, g.OwnerID, "expiry", fmt.Sprintf("gpu-grant-expiry-%d", g.ID), msg)
		if err == nil {
			err = db.Model(&g).Update("reminded", true).Error
		}
		failures = errors.Join(failures, err)
	}
	return failures
}
