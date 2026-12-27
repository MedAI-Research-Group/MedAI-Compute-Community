package instance

import (
	"errors"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type OutputQuery struct {
	Viewer        string   `json:"viewer"`
	Owner         string   `json:"owner"`
	Workspace     string   `json:"workspace"`
	ViewerVersion uint64   `json:"viewerVersion"`
	OwnerVersion  uint64   `json:"ownerVersion"`
	Runs          []string `json:"runs"`
	Before        uint     `json:"before"`
}

type OutputSummary struct {
	Run          string    `json:"run"`
	ExperimentID string    `json:"experimentId"`
	FinishedAt   time.Time `json:"finishedAt"`
	Status       string    `json:"status"`
	Cursor       uint      `json:"cursor"`
}

type pulseIdentity struct {
	subject string
	version uint64
}

func (id pulseIdentity) member(db *gorm.DB) (system.SysUser, error) {
	var u system.SysUser
	if err := db.Where("external_sub = ?", id.subject).Take(&u).Error; err != nil {
		return u, err
	}
	if u.ExternalSub == nil || *u.ExternalSub != id.subject || !u.ComputeAccessEnabled() ||
		u.ComputeRole != "member" || id.version == 0 || u.SessionVersion != id.version {
		return u, ErrGPUReportDenied
	}
	return u, nil
}

// Missing identities and grants deny access. Preserve database and context
// failures so callers can retry without treating an outage as revocation.
func outputAccessError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrGPUReportDenied
	}
	return err
}

func outputMember(db *gorm.DB, id pulseIdentity) (uint, error) {
	u, err := id.member(db)
	if err != nil {
		return 0, outputAccessError(err)
	}
	if u.UUID == uuid.Nil {
		return 0, ErrGPUReportDenied
	}
	return u.ID, nil
}

// Pulse attests both current memberships. Check the Compute grants and the
// launch snapshot too. ResearchBinding is a launch cache that viewers may
// never populate. No free text or artifact locations leave Compute.
func OutputExperiments(db *gorm.DB, q OutputQuery) ([]OutputSummary, error) {
	if q.Workspace == "" || q.Owner == "" || q.Viewer == "" {
		return nil, ErrGPUReportDenied
	}
	viewer, err := outputMember(db, pulseIdentity{q.Viewer, q.ViewerVersion})
	if err != nil {
		return nil, err
	}
	owner, err := outputMember(db, pulseIdentity{q.Owner, q.OwnerVersion})
	if err != nil {
		return nil, err
	}
	if viewer != owner {
		var grant model.ExperimentGrant
		if err := db.Where("viewer_id = ? AND owner_id = ?", viewer, owner).First(&grant).Error; err != nil {
			return nil, outputAccessError(err)
		}
	}
	query := db.Select("id", "owner_id", "owner_subject", "run", "metadata", "experiment", "finished_at", "status").Where("owner_id = ? AND owner_subject = ? AND finished_at IS NOT NULL", owner, q.Owner)
	if q.Runs != nil {
		query = query.Where("run IN ?", q.Runs)
	}
	if q.Before > 0 {
		query = query.Where("id < ?", q.Before)
	}
	rows := make([]OutputSummary, 0)
	for {
		var batch []model.TrainingRun
		if err := query.Session(&gorm.Session{}).Order("id DESC").Limit(100).Find(&batch).Error; err != nil {
			return nil, err
		}
		for _, r := range batch {
			id, err := uuid.Parse(r.Run)
			if err != nil || id.String() != r.Run || r.OwnerSubject != q.Owner || r.Metadata.WorkspaceID != q.Workspace {
				continue
			}
			switch r.Status {
			case "success", "failed", "cancelled", "interrupted":
				rows = append(rows, OutputSummary{r.Run, ExperimentID(r), *r.FinishedAt, r.Status, r.ID})
				if len(rows) == 50 {
					return rows, nil
				}
			}
		}
		if len(batch) < 100 {
			return rows, nil
		}
		query = query.Session(&gorm.Session{}).Where("id < ?", batch[len(batch)-1].ID)
	}
}
