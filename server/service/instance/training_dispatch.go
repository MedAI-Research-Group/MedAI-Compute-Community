package instance

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"gorm.io/gorm"
)

func trainingCipher() (cipher.AEAD, error) {
	key, err := os.ReadFile(os.Getenv("MEDAI_TRAINING_KEY_FILE"))
	defer clear(key)
	if err != nil || len(key) != 32 {
		return nil, errors.New("训练排队密钥不可用，请联系管理员")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errTraining
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// The completion action is deliberately editable while waiting. Bind the
// command to immutable submission data and the exact approved source session.
func trainingAAD(r *model.TrainingRun, inst model.Instance, q *model.GPURequest) []byte {
	b, _ := json.Marshal([]any{"training-v1", r.Run, r.RequestHash, r.OwnerID, r.OwnerUUID, r.SessionVersion, r.NodeID, r.InstanceID, r.DirectoryID, r.Container, r.Boot, r.Image, r.Project, r.Cards, r.Notification, inst.MountedDatasets, inst.DatasetMounts})
	if len(inst.ModelMounts) > 0 {
		b, _ = json.Marshal([]any{"training-models-v1", json.RawMessage(b), inst.ModelMounts})
	}
	// Keep legacy immediate single-card ciphertext readable. Schedule changes
	// require authenticating the old envelope and sealing a new one.
	if r.Cards == 2 || q.StartsAt != nil || q.EndsAt != nil || q.ShortJob {
		stamp := func(t *time.Time) int64 {
			if t == nil {
				return 0
			}
			return t.Unix()
		}
		b, _ = json.Marshal([]any{"training-v2", json.RawMessage(b), r.Minutes, stamp(q.StartsAt), stamp(q.EndsAt), q.ShortJob})
	}
	if q.AllowBorrow {
		b = append(b, []byte(":allowBorrow")...)
	}
	return b
}

func currentTrainingGrant(ctx context.Context, db *gorm.DB, r *model.TrainingRun) bool {
	var u system.SysUser
	return db.First(&u, r.OwnerID).Error == nil && utils.RequireCurrentComputeGrant(ctx, &u) == nil && u.UUID.String() == r.OwnerUUID && u.SessionVersion == r.SessionVersion && u.ComputeRole == "member" && u.AuthorityId == system.MedAIMemberAuthority
}

func trainingQueueInput(r model.TrainingRun, cards int64, borrow bool, start, end *time.Time) QueueInput {
	return QueueInput{
		InstanceID: r.InstanceID, GPUs: cards, AllowBorrow: borrow, StartsAt: start, EndsAt: end,
		AutoStart: true, AllowSwitch: true, training: true, minutes: r.Minutes,
	}
}

func enqueueTraining(ctx context.Context, db *gorm.DB, r model.TrainingRun, c TrainingChange) (model.TrainingRun, error) {
	if !c.AllowSwitch {
		return r, errors.New("请先保存工作并单独确认到号时中断当前会话")
	}
	if !currentTrainingGrant(ctx, db, &r) {
		return r, errTraining
	}
	aead, err := trainingCipher()
	if err != nil {
		return r, err
	}
	policy, err := queuePolicy(db)
	if err != nil {
		return r, errQueueChanged
	}
	q := model.GPURequest{OwnerID: r.OwnerID}
	in := trainingQueueInput(r, int64(r.Cards), c.AllowBorrow, c.StartsAt, c.EndsAt)
	in.Waitlist, in.ShortJob = c.Waitlist, c.ShortJob
	if err = prepareQueue(ctx, db, &q, in, policy, time.Now().UTC()); err != nil {
		return r, err
	}
	inst, err := queueOwner(db, &q)
	if err != nil || !sameTrainingSource(&r, &q, inst) {
		return r, errQueueChanged
	}
	r.Status = "queued"
	r.DeferredCommand = aead.Seal(nil, nil, []byte(c.Command), trainingAAD(&r, inst, &q))
	if err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&r).Error; err != nil {
			return err
		}
		q.TrainingRunID = r.ID
		return saveRequest(tx, &q)
	}); err != nil {
		return r, errTraining
	}
	r.Queue = &q
	return r, nil
}

func sameTrainingSource(r *model.TrainingRun, q *model.GPURequest, inst model.Instance) bool {
	return q.AutoStart && q.AllowSwitch && r.Submission != nil &&
		q.OwnerUUID == r.OwnerUUID && q.SessionVersion == r.SessionVersion &&
		q.NodeID == r.NodeID && q.GPUs == int64(r.Cards) &&
		q.OriginalRun == r.Boot && q.OriginalCID == r.Container &&
		value(inst.ContainerId) == r.Container && value(inst.ContainerStatus) == "running" &&
		value(inst.WorkDirectoryID) == r.DirectoryID
}

type trainingDispatchKey struct{}
type trainingDispatch struct {
	request         *model.GPURequest
	run             model.TrainingRun
	command         []byte
	container, boot string
}

func trainingDispatchFrom(ctx context.Context) *trainingDispatch {
	d, _ := ctx.Value(trainingDispatchKey{}).(*trainingDispatch)
	return d
}

const (
	dispatchGrantChanged   = "授权或原会话已变化，未切换，请重新确认并提交"
	dispatchKeyUnavailable = "排队密钥不可用，未启动训练，请联系管理员"
	dispatchDataInvalid    = "排队命令或挂载信息无法验证，未启动训练，请重新提交"
	dispatchCheckFailed    = "启动前环境复核失败，请检查会话、镜像、挂载、额度与通知设置后重新提交"
	dispatchSwitchFailed   = "未能安全切换当前会话，请检查任务和授权后重新提交"
)

func dispatchTraining(ctx context.Context, db *gorm.DB, q *model.GPURequest, inst model.Instance) error {
	fail := func(reason string) error {
		finishRequest(q, time.Now().UTC(), "failed", reason)
		return saveRequest(db.WithContext(context.WithoutCancel(ctx)), q)
	}
	r, err := queuedTraining(db, q)
	if err != nil {
		return err
	}
	if !sameTrainingSource(&r, q, inst) || !currentTrainingGrant(ctx, db, &r) || trainingWindow(queueContext(ctx, q.ID, false), db, &r, q, time.Now().UTC()) != nil {
		return fail(dispatchGrantChanged)
	}
	aead, err := trainingCipher()
	if err != nil {
		return fail(dispatchKeyUnavailable)
	}
	command, err := aead.Open(nil, nil, r.DeferredCommand, trainingAAD(&r, inst, q))
	if err != nil {
		return fail(dispatchDataInvalid)
	}
	defer clear(command)
	ctx = queueContext(ctx, q.ID, false)
	var p TrainingPreview
	if err = checkSubmission(ctx, &r, &p, nil); err != nil || !p.Queue {
		return fail(dispatchCheckFailed)
	}
	d := &trainingDispatch{run: r, command: command, request: q}
	ctx = context.WithValue(ctx, trainingDispatchKey{}, d)
	if err = claimQueue(ctx, q, true, true, time.Now().UTC()); err != nil && q.Status == "held" {
		return fail(dispatchSwitchFailed)
	}
	return err
}

// Save the queue receipt, bind the verified candidate generation and consume
// the ciphertext atomically before creating any exec. Never replay on restart.
func (d *trainingDispatch) launch(ctx context.Context, db *gorm.DB, q *model.GPURequest) error {
	r := &d.run
	if d.container == "" || d.boot == "" || q.TrainingRunID != r.ID {
		return errTraining
	}
	r.Container, r.Boot, r.Status, r.DeferredCommand = d.container, d.boot, "starting", nil
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := saveRequest(tx, q); err != nil {
			return err
		}
		result := tx.Model(r).Where("status = ? AND finished_at IS NULL", "queued").Select("Container", "Boot", "Status", "DeferredCommand").Updates(r)
		if result.Error != nil || result.RowsAffected != 1 {
			return errTraining
		}
		return nil
	}); err != nil {
		return err
	}
	attempted := false
	err := checkSubmission(ctx, r, &TrainingPreview{}, func(cli *engine.Client, user string) error {
		if !currentTrainingGrant(ctx, db, r) {
			return errTraining
		}
		attempted = true
		return startTrainingExec(ctx, db, cli, r, user, "medai-"+r.Run, strings.TrimPrefix(strings.TrimPrefix(r.Project, "/data"), "/"), string(d.command))
	})
	if err != nil && !attempted {
		return finishTraining(db, r, "interrupted", "开机后复核失败，未启动训练，已保留实例，请核对资源")
	}
	return err
}
