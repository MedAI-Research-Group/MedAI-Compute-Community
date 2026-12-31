// Package transfer owns the approval record and its immutable transfer manifest.
package transfer

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/service/checkpoint"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
)

const ChunkSize = 8 << 20
const retention = 7 * 24 * time.Hour

type File = filemanager.TransferFile

type Request struct {
	ID            uint   `json:"id"`
	Action        string `json:"action,omitempty"`
	Kind          string `json:"kind"`
	Visibility    string `json:"visibility"`
	Storage       string `json:"storage,omitempty"`
	ResourceID    string `json:"resourceId,omitempty"`
	BaseVersionID uint   `json:"baseVersionId,omitempty"`
	PublicRequest bool   `json:"publicRequest,omitempty"`
	Name          string `json:"name"`
	Description   string `json:"description,omitempty"`
	Version       string `json:"version"`
	DirectoryID   uint   `json:"directoryId,omitempty"`
	Destination   string `json:"destination,omitempty"`
	Source        string `json:"source"`
	SourceID      uint   `json:"sourceId,omitempty"`
	SourcePath    string `json:"sourcePath,omitempty"`
	Run           string `json:"run,omitempty"`
	Digest        string `json:"digest,omitempty"`
	IndexHash     string `json:"indexHash,omitempty"`
	Files         []File `json:"files"`
	Folder        bool   `json:"folder"`
	Extract       bool   `json:"extract"`
	ExpandedSize  int64  `json:"expandedSize,omitempty"`
	Reason        string `json:"reason"`
	Confirmed     bool   `json:"confirmed"`
	PriorID       uint   `json:"priorId,omitempty"`
	// Source registration only. These values are never copied into an application.
	OwnerID uint   `json:"ownerId,omitempty"`
	Label   string `json:"label,omitempty"`
	Profile string `json:"profile,omitempty"`
	Path    string `json:"path,omitempty"`
}

type Event struct {
	Time  time.Time `json:"time"`
	Actor uint      `json:"actor"`
	State string    `json:"state"`
	Text  string    `json:"text"`
}

type Job struct {
	Request
	BaseSize         int64             `json:"baseSize,omitempty"`
	BaseCount        int               `json:"baseCount,omitempty"`
	BaseDigest       string            `json:"baseDigest,omitempty"`
	BaseFiles        []File            `json:"baseFiles,omitempty"`
	Training         *checkpoint.Index `json:"training,omitempty"`
	OwnerID          uint              `json:"ownerId"`
	Owner            string            `json:"owner"`
	ApprovedBy       uint              `json:"approvedBy,omitempty"`
	State            string            `json:"state"`
	Submitted        time.Time         `json:"submitted"`
	ExpiresAt        *time.Time        `json:"expiresAt,omitempty"`
	SSHCodeExpiresAt *time.Time        `json:"sshCodeExpiresAt,omitempty"`
	SSHCode          string            `json:"-"` // Returned only once to the owner, never serialized into Job.
	Size             int64             `json:"size"`
	Received         int64             `json:"received"`
	Reserved         int64             `json:"reserved"`
	Rejection        string            `json:"rejection,omitempty"`
	Message          string            `json:"message"`
	Result           string            `json:"result,omitempty"`
	Events           []Event           `json:"events"`
}

// Keep the secret staging key out of application JSON. The accounting columns
// let admission sum outstanding reservations without loading other manifests.
type Record struct {
	ID         uint   `gorm:"primaryKey"`
	OwnerID    uint   `gorm:"index;not null"`
	State      string `gorm:"index;size:16"`
	Key        string `gorm:"size:36;uniqueIndex"`
	SSHBinding string `gorm:"size:64" json:"-"`
	SSHGrant   string `gorm:"size:64" json:"-"`
	Pool       string `gorm:"size:16"`
	Device     string `gorm:"size:32"`
	Remaining  int64
	Publishing bool // Saved before rename. Resolve the receipt before expiring a possibly published task.
	Cleanup    bool
	UpdatedAt  time.Time
	Summary    string `gorm:"type:longtext" json:"-"`
	Job        Job    `gorm:"serializer:json;type:longtext"`
}

func (Record) TableName() string { return "transfer_jobs" }

// TargetError is a library validation message safe to show to the applicant.
type TargetError string

func (e TargetError) Error() string { return string(e) }

var (
	errDenied   = errors.New("传输不存在或无权操作")
	errState    = errors.New("当前状态不允许此操作，请刷新后重试")
	errStore    = errors.New("暂时无法保存或读取传输记录")
	errInvalid  = errors.New("请核实来源、文件清单、目标、用途和授权声明")
	errConflict = errors.New("目标已存在或不可写，请重新确认落点或版本")
	errCapacity = errors.New("硬配额未生效或剩余空间不足，请检查配额与其他任务的预留")
)

func (j *Job) transition(actor uint, state, text string) {
	j.State, j.Message = state, text
	j.Events = append(j.Events, Event{Time: time.Now().UTC(), Actor: actor, State: state, Text: text})
}

// List views must never fetch the stored manifest or event history.
func summaryFor(j Job) (string, error) {
	j.BaseFiles = nil
	j.Files, j.Events, j.Training = nil, nil, nil
	j.Description, j.SourcePath, j.Destination, j.Reason, j.Run, j.IndexHash, j.Digest = "", "", "", "", "", "", ""
	raw, err := json.Marshal(j)
	return string(raw), err
}

func (rec *Record) save(ctx context.Context) error {
	// Verification can return to a resumable failure. Block login while it
	// runs, but retain the binding until the result is final.
	if rec.Job.Source == "ssh" && rec.Job.State != "verifying" && !rec.Job.canUseSSH() {
		rec.SSHBinding, rec.SSHGrant, rec.Job.SSHCodeExpiresAt = "", "", nil
	}
	summary, err := summaryFor(rec.Job)
	if err != nil {
		return errStore
	}
	rec.Summary = summary
	rec.State = rec.Job.State
	rec.OwnerID = rec.Job.OwnerID
	db := global.GVA_DB.WithContext(ctx)
	if rec.ID == 0 {
		if db.Create(rec).Error != nil {
			return errStore
		}
		rec.Job.ID = rec.ID
	} else if res := db.Model(rec).Select("*").Updates(rec); res.Error != nil || res.RowsAffected != 1 {
		return errStore
	}
	return nil
}

func load(ctx context.Context, owner uint, admin bool, id uint) (Record, error) {
	var rec Record
	if id == 0 {
		return rec, errDenied
	}
	db := global.GVA_DB.WithContext(ctx)
	if !admin {
		db = db.Where("owner_id = ?", owner)
	}
	if db.First(&rec, id).Error != nil {
		return Record{}, errDenied
	}
	rec.Job.ID = rec.ID
	return rec, nil
}

func Get(ctx context.Context, owner uint, admin bool, id uint) (Job, error) {
	r, err := load(ctx, owner, admin, id)
	return r.Job, err
}
func List(ctx context.Context, owner uint, admin bool) ([]Job, error) {
	db := global.GVA_DB.WithContext(ctx)
	if !admin {
		db = db.Where("owner_id = ?", owner)
	}
	var rows []Record
	if db.Select("id", "state", "summary").Order("id DESC").Find(&rows).Error != nil {
		return nil, errStore
	}
	jobs := make([]Job, len(rows))
	for i, r := range rows {
		if r.Summary == "" {
			// Upgrade one old record at a time, without overwriting a concurrent save.
			rec, err := load(ctx, owner, admin, r.ID)
			if err != nil {
				return nil, err
			}
			r.Summary, err = summaryFor(rec.Job)
			if err != nil {
				return nil, errStore
			}
			r.State = rec.State
			if err := global.GVA_DB.WithContext(ctx).Model(&Record{}).Where("id = ? AND (summary IS NULL OR summary = '')", r.ID).UpdateColumn("summary", r.Summary).Error; err != nil {
				return nil, errStore
			}
		}
		if json.Unmarshal([]byte(r.Summary), &jobs[i]) != nil {
			return nil, errStore
		}
		jobs[i].ID, jobs[i].State = r.ID, r.State
	}
	return jobs, nil
}

type library struct {
	plan   func(context.Context, *Job) (string, error)
	commit func(context.Context, *Job) (uint, error)
}

var libraries = map[string]library{}

type verifier func(context.Context, *Job, *os.Root) error

var verifiers = map[string]verifier{}

// RegisterVerifier installs library-specific validation for the verified
// staging directory. No partial library version is visible at this point.
func RegisterVerifier(kind string, verify func(context.Context, *Job, *os.Root) error) {
	if (kind != "dataset" && kind != "model") || verify == nil || verifiers[kind] != nil {
		panic("invalid transfer verifier: " + kind)
	}
	verifiers[kind] = verify
}

// Register is called during initialization. Only the library decides its
// internal destination. Commit must return the same version ID on replay.
func Register(kind string, plan func(context.Context, *Job) (string, error), commit func(context.Context, *Job) (uint, error)) {
	if (kind != "dataset" && kind != "model") || plan == nil || commit == nil || libraries[kind].plan != nil {
		panic("invalid transfer adapter: " + kind)
	}
	libraries[kind] = library{plan, commit}
}
