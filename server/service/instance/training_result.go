package instance

import (
	"context"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
)

type TrainingRecord struct {
	model.TrainingRun
	ActionOutcome string `json:"actionOutcome,omitempty"`
	Delivery      string `json:"delivery,omitempty"`
	Attempts      int    `json:"attempts,omitempty"`
}

// A notification may outlive the history page. Never use its ID as authorization.
func TrainingResult(ctx context.Context, owner, id uint) (TrainingRecord, error) {
	db := global.GVA_DB.WithContext(ctx)
	var r model.TrainingRun
	var inst model.Instance
	if owner == 0 || id == 0 || db.Where("owner_id = ? AND finished_at IS NOT NULL", owner).First(&r, id).Error != nil ||
		r.InstanceID == 0 || db.Where("user_id = ?", owner).First(&inst, r.InstanceID).Error != nil {
		return TrainingRecord{}, errTraining
	}
	rows := trainingResults(db, owner, []model.TrainingRun{r})
	return rows[0], nil
}

func trainingActionOutcome(r model.TrainingRun) string {
	switch {
	case r.FinishedAt == nil && r.Claimed:
		return "processing"
	case r.FinishedAt == nil:
		return ""
	case r.ActionFailed:
		return "unverified"
	case r.Status != "success" || r.Action == "keep":
		return "retained"
	case !r.Claimed:
		return "skipped"
	case r.Action == "cpu" || r.Action == "stop":
		return r.Action
	default:
		return "unverified"
	}
}

func trainingResults(db *gorm.DB, owner uint, runs []model.TrainingRun) []TrainingRecord {
	rows := make([]TrainingRecord, len(runs))
	index := make(map[string]int)
	var events []string
	for i, r := range runs {
		row := &rows[i]
		row.TrainingRun = r
		row.ActionOutcome = trainingActionOutcome(r)
		if r.FinishedAt == nil {
			continue
		}
		row.Delivery = "waiting"
		if r.Notified {
			row.Delivery = "unavailable"
		}
		event := noticeEvent(r.Run)
		index[event] = i
		events = append(events, event)
	}
	if len(events) == 0 {
		return rows
	}
	var notices []model.Notice
	if err := db.Select("event", "status", "attempts").Where("owner_id = ? AND kind = ? AND event IN ?", owner, "training", events).Find(&notices).Error; err != nil {
		// Delivery diagnostics must never make training history unavailable.
		for _, i := range index {
			rows[i].Delivery = "unknown"
		}
		return rows
	}
	for _, n := range notices {
		i := index[n.Event]
		rows[i].Delivery, rows[i].Attempts = n.Status, n.Attempts
	}
	return rows
}
