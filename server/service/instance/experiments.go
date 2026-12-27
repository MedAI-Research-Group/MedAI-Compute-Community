package instance

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func prepareExperiment(c *TrainingChange) error {
	c.Experiment = strings.TrimSpace(c.Experiment)
	if utf8.RuneCountInString(c.Experiment) > 128 || strings.IndexFunc(c.Experiment, unicode.IsControl) >= 0 {
		return errors.New("请核对实验名称")
	}
	for k, v := range c.Parameters {
		valid := v >= 1 && v <= 1000000 && v == math.Trunc(v)
		switch k {
		case "epochs", "batchSize":
		case "seed":
			valid = v >= 0 && v <= math.MaxUint32 && v == math.Trunc(v)
		case "learningRate":
			valid = v > 0 && v <= 100
		default:
			valid = false
		}
		if !valid {
			return errors.New("超参数仅支持有效的学习率、批大小、轮次和随机种子")
		}
	}
	return nil
}

// Keep a provisional assignment for cancellations before exec. At launch,
// replace it from the response itself, never from another request's cache.
func captureResearch(ctx context.Context, db *gorm.DB, r *model.TrainingRun) error {
	var u system.SysUser
	if db.First(&u, r.OwnerID).Error != nil || u.UUID.String() != r.OwnerUUID || u.SessionVersion != r.SessionVersion || value(u.ExternalSub) != r.OwnerSubject {
		return errTraining
	}
	if u.ExternalSub == nil {
		return nil
	}
	b, err := utils.PulseResearchBinding(ctx, u)
	if err != nil {
		return errTraining
	}
	var current system.SysUser
	if db.Where("uuid = ? AND external_sub = ? AND session_version = ?", u.UUID, r.OwnerSubject, r.SessionVersion).First(&current, u.ID).Error != nil || !current.ComputeAccessEnabled() || current.ComputeRole != "member" {
		return errTraining
	}
	if err := db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&b).Error; err != nil {
		return err
	}
	r.Metadata.WorkspaceID, r.Metadata.DirectionID, r.Metadata.Direction = b.WorkspaceID, b.DirectionID, b.Direction
	return nil
}

// CaptureTrainingMetadata is called once after authorization and mount checks,
// immediately before creating the training exec. Never call it on recovery.
func CaptureTrainingMetadata(ctx context.Context, db *gorm.DB, r *model.TrainingRun, inst model.Instance, cli *engine.Client, user string) error {
	if r.OwnerID == 0 || value(inst.UserId) != int64(r.OwnerID) || inst.ID != r.InstanceID || r.StartedAt != nil || r.FinishedAt != nil || r.ExecID != "" {
		return errTraining
	}
	if err := captureResearch(ctx, db, r); err != nil {
		return err
	}
	m := model.RunMetadata{Parameters: r.Metadata.Parameters, WorkspaceID: r.Metadata.WorkspaceID, DirectionID: r.Metadata.DirectionID, Direction: r.Metadata.Direction}
	if spec, err := storedInstanceSpec(db, inst); err == nil {
		m.CPU, m.Memory = spec.CpuCores, spec.MemoryGb
	}
	cards := len(inst.GPUDeviceIDs)
	r.Cards, m.GPUCount = cards, &cards
	if len(inst.MountedDatasets) == 0 || len(inst.DatasetMounts) > 0 {
		m.Datasets = []model.RunDataset{}
		for _, d := range inst.DatasetMounts {
			m.Datasets = append(m.Datasets, model.RunDataset{Reference: d.Reference, Visibility: d.Visibility, Version: d.Version})
		}
	}
	if cli != nil && user != "" && !strings.HasPrefix(user, "0:") {
		m.Commit, m.Dirty = probeProjectGit(ctx, cli, r.Container, user, r.Project)
	}
	r.Metadata = m
	return nil
}

// A name is unique within the member's immutable identity. This also groups
// pre-migration submissions without changing or relabelling historical rows.
func ExperimentID(r model.TrainingRun) string {
	name := strings.TrimSpace(r.Experiment)
	if name == "" {
		name = "手工登记"
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s", r.OwnerID, name))))
}

// Session UUIDs rotate when a grant changes. Require both the local owner and
// the stable linked subject. Old rows only have the original UUID as evidence.
func ownedExperiments(db *gorm.DB, account system.SysUser) *gorm.DB {
	return db.Model(&model.TrainingRun{}).Where("owner_id = ?", account.ID).
		Where("((owner_subject <> '' AND owner_subject = ?) OR ((owner_subject IS NULL OR owner_subject = '') AND owner_uuid = ?))", value(account.ExternalSub), account.UUID.String())
}

type ExperimentRun struct {
	model.TrainingRun
	AccountID    uint   `json:"accountId"`
	ExperimentID string `json:"experimentId"`
	Source       string `json:"source"`
}

func ExperimentArchive(ctx context.Context, owner, before uint) ([]ExperimentRun, error) {
	db := global.GVA_DB.WithContext(ctx)
	var account system.SysUser
	if owner == 0 || db.First(&account, owner).Error != nil || !account.ComputeAccessEnabled() || account.ComputeRole != "member" {
		return nil, errTraining
	}
	q := ownedExperiments(db, account)
	if before > 0 {
		q = q.Where("id < ?", before)
	}
	var runs []model.TrainingRun
	if err := q.Order("id DESC").Limit(100).Find(&runs).Error; err != nil {
		return nil, err
	}
	rows := make([]ExperimentRun, 0, len(runs))
	for _, r := range runs {
		r.Experiment = strings.TrimSpace(r.Experiment)
		if r.Experiment == "" {
			r.Experiment = "手工登记"
		}
		source := "manual"
		if r.Submission != nil {
			source = "submit"
		}
		rows = append(rows, ExperimentRun{TrainingRun: r, AccountID: owner, ExperimentID: ExperimentID(r), Source: source})
	}
	return rows, nil
}
