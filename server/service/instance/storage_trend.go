package instance

import (
	"context"
	"os"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CollectStorageSnapshot stores the first scan of each Shanghai day atomically.
// Restarts skip the expensive scan. Concurrent collectors use the same keys.
func CollectStorageSnapshot(ctx context.Context, now time.Time) error {
	db := global.GVA_DB.WithContext(ctx)
	day := now.In(usageZone).Format(time.DateOnly)
	var n int64
	if err := db.Model(&model.StorageSnapshot{}).Where("day = ?", day).Count(&n).Error; err != nil || n > 0 {
		return err
	}
	report, err := StorageQuotaReport(ctx, 0, true)
	if err != nil {
		return err
	}
	_, datasetErr := os.Stat(storageRoot("public"))
	_, workErr := os.Stat(storageRoot("workspace"))
	var identities []reportIdentity
	if err := reportIdentities(db).Scan(&identities).Error; err != nil {
		return err
	}
	scopes := make(map[uint]reportIdentity, len(identities))
	for _, identity := range identities {
		scopes[identity.OwnerID] = identity
	}
	var rows []model.StorageSnapshot
	add := func(kind string, owner uint, u storageUsage, rootErr error) {
		row := model.StorageSnapshot{Day: day, Kind: kind, OwnerID: owner, SampledAt: now.UTC(), IdleBytes: int64(u.IdleBytes), Enforced: u.Enforced}
		row.OwnerSubject, row.WorkspaceID = scopes[owner].OwnerSubject, scopes[owner].WorkspaceID
		if !u.Unknown && rootErr == nil {
			used := int64(u.UsedBytes)
			row.UsedBytes = &used
		}
		if u.LimitGiB > 0 {
			row.LimitGiB = &u.LimitGiB
		}
		rows = append(rows, row)
	}
	add("public", 0, report.Public, datasetErr)
	for _, a := range report.Accounts {
		add("workspace", a.OwnerID, a.Workspace, workErr)
		add("private", a.OwnerID, a.Private, datasetErr)
	}
	return db.Transaction(func(tx *gorm.DB) error {
		return tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(rows, 100).Error
	})
}

type StorageTrend struct {
	Earliest map[string]string `json:"earliest"`
	Days     []storageDay      `json:"days"`
}
type storageDay struct {
	Day       string       `json:"day"`
	Workspace storagePoint `json:"workspace"`
	Private   storagePoint `json:"private"`
	Public    storagePoint `json:"public"`
}
type storagePoint struct {
	Status     string `json:"status"`
	UsedBytes  *int64 `json:"usedBytes"`
	IdleBytes  *int64 `json:"idleBytes,omitempty"`
	LimitGiB   *int64 `json:"limitGiB"`
	Enforced   bool   `json:"enforced"`
	DeltaBytes *int64 `json:"deltaBytes"`
}

// Apply today's report grants before aggregation, including for the first
// available date. A partial sum would make a missing member look like cleanup.
func storageTrend(db *gorm.DB, f UsageFilter, owners []uint) (*StorageTrend, error) {
	if f.Owner != 0 {
		owners = []uint{f.Owner}
	} else if f.Admin {
		if err := db.Model(&system.SysUser{}).Pluck("id", &owners).Error; err != nil {
			return nil, err
		}
	}
	trend := &StorageTrend{Earliest: make(map[string]string)}
	for _, kind := range []string{"workspace", "private", "public"} {
		ids := owners
		if kind == "public" {
			ids = []uint{0}
		}
		q := db.Model(&model.StorageSnapshot{}).Where("kind = ? AND owner_id IN ?", kind, ids).Group("day")
		if kind != "public" {
			q = f.snapshots(q)
		}
		var first []string
		if err := q.Session(&gorm.Session{}).Having("COUNT(used_bytes) = ?", len(ids)).Order("day").Limit(1).Pluck("day", &first).Error; err != nil {
			return nil, err
		}
		if len(first) > 0 {
			trend.Earliest[kind] = first[0]
		}
		var totals []struct {
			Day                            string
			Measured, Configured, Verified int
			Used, Idle, Quota              int64
		}
		err := q.Where("day >= ? AND day <= ?", f.From.In(usageZone).Format(time.DateOnly), f.To.Add(-time.Nanosecond).In(usageZone).Format(time.DateOnly)).
			Select(`day, COUNT(used_bytes) AS measured, COUNT(limit_gib) AS configured,
    SUM(CASE WHEN enforced THEN 1 ELSE 0 END) AS verified,
    COALESCE(SUM(used_bytes),0) AS used, SUM(idle_bytes) AS idle, COALESCE(SUM(limit_gib),0) AS quota`).Order("day").Scan(&totals).Error
		if err != nil {
			return nil, err
		}
		var previous *int64
		j := 0
		for d, i := f.From.In(usageZone), 0; d.Before(f.To); d, i = d.AddDate(0, 0, 1), i+1 {
			day := d.Format(time.DateOnly)
			if i == len(trend.Days) {
				trend.Days = append(trend.Days, storageDay{Day: day})
			}
			entry := &trend.Days[i]
			p := &entry.Workspace
			if kind == "private" {
				p = &entry.Private
			} else if kind == "public" {
				p = &entry.Public
			}
			p.Status = "missing"
			if j < len(totals) && totals[j].Day == day {
				row := &totals[j]
				j++
				if row.Configured == len(ids) {
					p.LimitGiB = &row.Quota
					p.Enforced = row.Verified == len(ids)
				}
				if row.Measured == len(ids) {
					p.Status = "ok"
					p.UsedBytes = &row.Used
					if kind == "workspace" {
						p.IdleBytes = &row.Idle
					}
					if previous != nil {
						delta := row.Used - *previous
						p.DeltaBytes = &delta
					}
				}
			} else if len(first) == 0 || day < first[0] {
				p.Status = "history"
			}
			previous = p.UsedBytes
		}
	}
	return trend, nil
}
