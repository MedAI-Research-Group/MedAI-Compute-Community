package instance

import (
	"context"
	"errors"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
)

var errTrainingCoverage = errors.New("个人额度不足，请先取得覆盖整个预约时段的授权")

type DualTrainingGap struct {
	CPU    int64      `json:"cpu"`
	Memory int64      `json:"memory"`
	GPU    int64      `json:"gpu"`
	Until  *time.Time `json:"until,omitempty"`
}

func dualTrainingGap(db *gorm.DB, a quotaAccount, id uint) *DualTrainingGap {
	if a.Available == nil {
		return nil
	}
	target := queueTarget(2)
	gap := &DualTrainingGap{CPU: max(0, target.CPU-a.Available.CPU), Memory: max(0, target.MemoryGiB-a.Available.MemoryGiB), GPU: max(0, target.GPU-a.Available.GPU)}
	if a.BaseLimit != nil {
		now := time.Now().UTC()
		var grant model.GPUGrant
		if db.Where("owner_id = ? AND instance_id = ? AND status = ? AND starts_at <= ? AND ends_at > ? AND reviewer_id > 0 AND reviewer_id <> owner_id", a.OwnerID, id, "approved", now, now).Order("id DESC").First(&grant).Error == nil {
			gap.Until = &grant.EndsAt
		}
	}
	return gap
}

// Estimates define the authorization window only. Only a separately
// confirmed short job can install a shutdown plan during handoff.
func trainingWindow(ctx context.Context, db *gorm.DB, r *model.TrainingRun, q *model.GPURequest, now time.Time) error {
	start := now
	end := start.Add(time.Duration(r.Minutes) * time.Minute)
	if q != nil {
		if q.TrainingRunID != 0 && q.Status != "authorization" && (q.StartsAt != nil && q.StartsAt.After(now) || q.Deadline != nil && !now.Before(*q.Deadline)) {
			return errQueueChanged
		}
		if q.StartsAt != nil && q.StartsAt.After(start) {
			start = *q.StartsAt
		}
		if q.EndsAt != nil {
			end = *q.EndsAt
		}
		if q.ShortJob && (q.EndsAt == nil || !end.After(now.Add(6*time.Minute))) || q.EndsAt != nil && !end.After(start) {
			return errQueueChanged
		}
	}
	if r.Cards != 2 {
		return nil
	}
	if !end.After(start) {
		return errQueueChanged
	}
	return windowQuota(ctx, db, model.GPURequest{OwnerID: r.OwnerID, InstanceID: r.InstanceID, GPUs: 2, StartsAt: &start, EndsAt: &end})
}

func admitApprovedTraining(ctx context.Context, db *gorm.DB, q *model.GPURequest, inst model.Instance, p model.GPUQueuePolicy, now time.Time) error {
	fail := func(reason string) error {
		finishRequest(q, now, "failed", reason)
		return saveRequest(db, q)
	}
	if q.TrainingRunID == 0 || q.GPUs != 2 {
		return errQueueChanged
	}
	r, err := queuedTraining(db, q)
	if err != nil {
		return err
	}
	if !sameTrainingSource(&r, q, inst) {
		return fail(dispatchGrantChanged)
	}
	if q.StartsAt != nil && !q.StartsAt.After(now) || q.ShortJob && (q.EndsAt == nil || !q.EndsAt.After(now.Add(6*time.Minute))) {
		return fail("等待授权期间已错过时段，请重新提交")
	}
	if err = trainingWindow(ctx, db, &r, q, now); errors.Is(err, errTrainingCoverage) {
		return nil
	} else if err != nil {
		return fail("无法核实双卡额度，请重新提交")
	}
	if !currentTrainingGrant(ctx, db, &r) {
		return fail(dispatchGrantChanged)
	}
	// Do not inherit time or priority from a request that was not eligible.
	next := *q
	next.CreatedAt, next.Priority = now, false
	ctx = context.WithValue(ctx, trainingDispatchKey{}, &trainingDispatch{run: r})
	in := QueueInput{AllowBorrow: q.AllowBorrow, training: true, minutes: r.Minutes, InstanceID: q.InstanceID, GPUs: 2, AutoStart: true, AllowSwitch: true, StartsAt: q.StartsAt, EndsAt: q.EndsAt, Waitlist: q.TrainingWaitlist, ShortJob: q.ShortJob}
	if err := prepareQueue(ctx, db, &next, in, p, now); err != nil {
		return fail("获批后未能排队或预约：" + err.Error())
	}
	if !sameTrainingSource(&r, &next, inst) {
		return fail(dispatchGrantChanged)
	}
	return saveRequest(db, &next)
}

// The client can choose a new window, never replace the original instance,
// session, command, card count or the permission to interrupt that session.
func rescheduleTraining(ctx context.Context, db *gorm.DB, q model.GPURequest, in QueueInput, cmd model.QueueCommand, p model.GPUQueuePolicy, now time.Time) error {
	r, err := queuedTraining(db, &q)
	if err != nil || !currentTrainingGrant(ctx, db, &r) {
		return errQueueChanged
	}
	inst, err := queueOwner(db, &q)
	if err != nil || !sameTrainingSource(&r, &q, inst) {
		return errQueueChanged
	}
	aead, err := trainingCipher()
	if err != nil {
		return err
	}
	command, err := aead.Open(nil, nil, r.DeferredCommand, trainingAAD(&r, inst, &q))
	if err != nil {
		return errTraining
	}
	defer clear(command)
	ctx = context.WithValue(ctx, trainingDispatchKey{}, &trainingDispatch{run: r})
	change := QueueInput{AllowBorrow: q.AllowBorrow, training: true, minutes: r.Minutes, InstanceID: q.InstanceID, GPUs: q.GPUs, AutoStart: true, AllowSwitch: true, StartsAt: in.StartsAt, EndsAt: in.EndsAt, Waitlist: in.Waitlist}
	if err := prepareQueue(ctx, db, &q, change, p, now); err != nil {
		return err
	}
	if q.Status == "authorization" {
		return errTrainingCoverage
	}
	if !sameTrainingSource(&r, &q, inst) {
		return errQueueChanged
	}
	sealed := aead.Seal(nil, nil, command, trainingAAD(&r, inst, &q))
	return db.Transaction(func(tx *gorm.DB) error {
		if err := saveRequest(tx, &q); err != nil {
			return err
		}
		result := tx.Model(&r).Where("status = ? AND finished_at IS NULL", "queued").Update("deferred_command", sealed)
		if result.Error != nil || result.RowsAffected != 1 {
			return errQueueChanged
		}
		return tx.Create(&cmd).Error
	})
}
