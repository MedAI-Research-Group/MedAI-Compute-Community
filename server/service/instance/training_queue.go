package instance

import (
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
)

func attachTrainingQueue(db *gorm.DB, run *model.TrainingRun) error {
	policy, err := queuePolicy(db)
	if err != nil {
		return err
	}
	rows, err := activeRequests(db)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	queueOrder(db, rows, policy, now)
	position := 0
	for _, q := range rows {
		if q.NodeID != run.NodeID {
			continue
		}
		if q.Status == "queued" {
			position++
		}
		if q.TrainingRunID != run.ID || q.InstanceID != run.InstanceID || q.OwnerID != run.OwnerID {
			continue
		}
		if q.Status == "queued" {
			q.Position = position
			q.Ahead = position - 1
			if bookingPeak(rows, q.NodeID, now, nil) > 0 {
				q.Reason += "，已确认的预约优先，需留足预约容量"
			}
		}
		run.Queue = &q
		break
	}
	return nil
}

func cancelQueuedTraining(db *gorm.DB, run *model.TrainingRun) error {
	var q model.GPURequest
	if db.Where("training_run_id = ? AND owner_id = ? AND instance_id = ? AND status IN ?", run.ID, run.OwnerID, run.InstanceID, []string{"queued", "held", "booked", "authorization"}).First(&q).Error != nil {
		return errTraining
	}
	finishRequest(&q, time.Now().UTC(), "cancelled", "已撤回训练，释放队列保留")
	return saveRequest(db, &q)
}

func queuedTraining(db *gorm.DB, q *model.GPURequest) (model.TrainingRun, error) {
	var r model.TrainingRun
	err := db.Where("owner_id = ? AND instance_id = ? AND status = ? AND finished_at IS NULL", q.OwnerID, q.InstanceID, "queued").First(&r, q.TrainingRunID).Error
	return r, err
}

func finishQueuedTraining(db *gorm.DB, q *model.GPURequest) error {
	r, err := queuedTraining(db, q)
	if err != nil {
		return err
	}
	r.DeferredCommand = nil
	status := "cancelled"
	if q.Status == "failed" {
		status = "interrupted"
	}
	return finishTraining(db, &r, status, q.Reason)
}
