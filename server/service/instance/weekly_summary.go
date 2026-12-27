package instance

import (
	"errors"
	"strconv"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
)

type WeeklyRun struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}
type WeekSummary struct {
	NextAfter string      `json:"next_after,omitempty"`
	CardHours float64     `json:"card_hours"`
	Runs      []WeeklyRun `json:"runs"`
}

var ErrWeeklyScope = errors.New("weekly summary unavailable for this scope")

// WeeklySummary returns only stable identifiers and platform-defined labels.
// Never copy free text from experiments, training results or instance names.
func WeeklySummary(db *gorm.DB, sub, workspace string, version uint64, week string, now time.Time) (WeekSummary, error) {
	return WeeklySummaryPage(db, sub, workspace, version, week, now, 0)
}

func WeeklySummaryPage(db *gorm.DB, sub, workspace string, version uint64, week string, now time.Time, after uint) (WeekSummary, error) {
	s := WeekSummary{Runs: []WeeklyRun{}}
	from, err := time.ParseInLocation(time.DateOnly, week, usageZone)
	if err != nil || from.Weekday() != time.Monday || workspace == "" || version == 0 {
		return s, ErrWeeklyScope
	}
	user, err := (pulseIdentity{sub, version}).member(db)
	if errors.Is(err, ErrGPUReportDenied) {
		return s, ErrWeeklyScope
	}
	if err != nil {
		return s, err
	}
	var binding model.ResearchBinding
	if err = db.Where("owner_uuid = ? AND workspace_id = ?", user.UUID.String(), workspace).Take(&binding).Error; err != nil {
		return s, err
	}
	from = from.UTC()
	to := from.Add(7 * 24 * time.Hour)
	if now.Before(to) {
		to = now.UTC()
	}
	if !from.Before(to) {
		return s, nil
	}
	var cards []model.GPUAllocation
	if err = db.Where("owner_id = ? AND owner_subject = ? AND workspace_id = ? AND started_at < ? AND (released_at IS NULL OR released_at > ?)", user.ID, sub, workspace, to, from).Find(&cards).Error; err != nil {
		return s, err
	}
	for _, a := range cards {
		s.CardHours += allocationHours(a, from, to)
	}
	var runs []model.TrainingRun
	q := db.Select("id", "metadata", "status").Where("owner_id = ? AND owner_subject = ? AND created_at < ? AND (finished_at IS NULL OR finished_at > ?)", user.ID, sub, to, from)
	pageFull := errors.New("weekly page complete")
	err = q.Where("id > ?", after).FindInBatches(&runs, 100, func(tx *gorm.DB, batch int) error {
		for _, r := range runs {
			if r.Metadata.WorkspaceID != workspace {
				continue
			}
			if len(s.Runs) >= 500 {
				s.NextAfter = s.Runs[len(s.Runs)-1].ID
				return pageFull
			}
			label := trainingLabels[r.Status]
			if label == "" {
				label = map[string]string{"queued": "排队中", "waiting": "等待中", "running": "运行中", "starting": "启动中"}[r.Status]
			}
			if label == "" {
				label = "待确认"
			}
			s.Runs = append(s.Runs, WeeklyRun{strconv.FormatUint(uint64(r.ID), 10), label})
		}
		return nil
	}).Error
	if errors.Is(err, pageFull) {
		return s, nil
	}
	return s, err
}
