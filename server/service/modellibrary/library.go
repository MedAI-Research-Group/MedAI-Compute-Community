//go:build linux

// Package modellibrary registers immutable versions after a transfer has been
// approved, verified and placed in the owner's protected library.
package modellibrary

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/flipped-aurora/gin-vue-admin/server/service/checkpoint"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Model struct {
	ID          uint   `json:"id"`
	OwnerID     uint   `json:"-" gorm:"uniqueIndex:library_model_name"`
	Visibility  string `json:"visibility" gorm:"size:12;uniqueIndex:library_model_name"`
	Name        string `json:"name" gorm:"size:160;uniqueIndex:library_model_name"`
	Description string `json:"description" gorm:"type:text"`
	// A public model may receive later releases from this same private model.
	OriginID uint      `json:"-"`
	Versions []Version `json:"versions" gorm:"-"`
}

type Version struct {
	ID           uint              `json:"id"`
	ModelID      uint              `json:"modelId" gorm:"uniqueIndex:library_live_version"`
	Version      string            `json:"version" gorm:"size:80;uniqueIndex:library_live_version"`
	Source       string            `json:"source" gorm:"size:200"`
	Size         int64             `json:"size"`
	Files        []File            `json:"files" gorm:"serializer:json;type:text"`
	Training     *checkpoint.Index `json:"training,omitempty" gorm:"serializer:json;type:text"`
	ReadyAt      time.Time         `json:"readyAt"`
	Directory    string            `json:"-" gorm:"size:64"`
	TaskKey      string            `json:"-" gorm:"size:64;uniqueIndex"`
	RetiredID    uint              `json:"-" gorm:"not null;default:0;uniqueIndex:library_live_version"`
	CleanupPool  string            `json:"-" gorm:"size:12;index"`
	CleanupOwner uint              `json:"-"`
	DeletedAt    gorm.DeletedAt    `json:"-"`
	MountPath    string            `json:"mountPath" gorm:"-"`
	Instances    []Reference       `json:"instances" gorm:"-"`
	ReviewStatus string            `json:"reviewStatus,omitempty" gorm:"-"`
	ReviewActive bool              `json:"reviewActive" gorm:"-"`
	ReviewReason string            `json:"reviewReason,omitempty" gorm:"-"`
}

type Reference struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}

type Review struct {
	ID            uint      `json:"id"`
	OwnerID       uint      `json:"-"`
	ModelID       uint      `json:"modelId"`
	VersionID     uint      `json:"versionId" gorm:"index"`
	Name          string    `json:"name"`
	Version       string    `json:"version"`
	Source        string    `json:"source"`
	License       string    `json:"license" gorm:"type:text"`
	Purpose       string    `json:"purpose" gorm:"type:text"`
	Restrictions  string    `json:"restrictions" gorm:"type:text"`
	Status        string    `json:"status" gorm:"size:20"`
	Reason        string    `json:"reason" gorm:"type:text"`
	ReviewerID    uint      `json:"-"`
	PublishedID   uint      `json:"publishedId,omitempty"`
	MoveOnPublish bool      `json:"moveOnPublish"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
	Files         []File    `json:"files,omitempty" gorm:"-"`
	FileCount     int       `json:"fileCount,omitempty" gorm:"-"`
	Stage         string    `json:"stage,omitempty" gorm:"-"`
	Copied        int64     `json:"copied" gorm:"-"`
	Size          int64     `json:"size"`
}

func (Model) TableName() string   { return "library_models" }
func (Version) TableName() string { return "library_model_versions" }
func (Review) TableName() string  { return "library_model_reviews" }

type Delivery struct {
	TaskID, OwnerID, ModelID, ApprovedBy                        uint
	Name, Description, Version, Visibility, Source, Destination string
	Verified, Admin, PublicRequest                              bool
	Size                                                        int64
	Files                                                       []File
	Training                                                    *checkpoint.Index
}

// Only these messages are safe to return through the model API. Other
// errors may contain database details or private filesystem paths.
type Message string

func (m Message) Error() string { return string(m) }

const (
	ErrDenied   Message = "模型或版本不可访问"
	ErrConflict Message = "模型名称或版本号已存在，请更换后重试"
	ErrContent  Message = "模型文件或授权清单已变化，请重新核验"
	ErrStorage  Message = "模型库存储不可用，请核对磁盘与配额"
)

func (d Delivery) owner() uint {
	if d.Visibility == "public" {
		return 0
	}
	return d.OwnerID
}

func validLabel(s string, max int) bool {
	return s != "" && strings.TrimSpace(s) == s && utf8.RuneCountInString(s) <= max && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (d Delivery) validate() error {
	if d.OwnerID == 0 || d.Visibility != "private" && !(d.Visibility == "public" && (d.Admin || d.PublicRequest && d.ModelID == 0 && d.Source == "local")) {
		return ErrDenied
	}
	if !validLabel(d.Name, 160) || !validLabel(d.Version, 80) || utf8.RuneCountInString(d.Description) > 4000 {
		return errors.New("请填写有效的模型名与版本号，简介最多 4000 字")
	}
	total, err := ValidateManifest(d.Files)
	if err != nil {
		return err
	}
	if total != d.Size {
		return ErrContent
	}
	for _, f := range d.Files {
		if f.SHA256 == "" {
			return ErrContent
		}
	}
	if d.Training != nil && (d.Visibility != "private" || d.Source != "workspace" || len(d.Files) != 1 || d.Files[0].SHA256 != d.Training.SHA256 || d.Size != d.Training.Size) {
		return ErrContent
	}
	return nil
}

func (d Delivery) target(db *gorm.DB) (Model, error) {
	model := Model{OwnerID: d.owner(), Visibility: d.Visibility, Name: d.Name, Description: d.Description}
	if d.ModelID == 0 {
		var n int64
		if err := db.Model(&Model{}).Where("owner_id = ? AND visibility = ? AND name = ?", model.OwnerID, model.Visibility, model.Name).Count(&n).Error; err != nil {
			return model, err
		}
		if n != 0 {
			return model, ErrConflict
		}
	} else {
		if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_id = ? AND visibility = ? AND name = ?", d.ModelID, model.OwnerID, model.Visibility, model.Name).First(&model).Error; err != nil {
			return model, ErrDenied
		}
		var n int64
		if err := db.Unscoped().Model(&Version{}).Where("model_id = ? AND version = ?", model.ID, d.Version).Count(&n).Error; err != nil {
			return model, err
		}
		if n != 0 {
			return model, ErrConflict
		}
	}
	return model, nil
}

// A tombstone keeps an old task from re-creating a deleted version.
func Receipt(db *gorm.DB, d Delivery) (uint, error) {
	var v Version
	err := db.Unscoped().Where("task_key = ?", fmt.Sprintf("task-%d", d.TaskID)).Limit(1).Find(&v).Error
	if err == nil && v.ID == 0 {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var m Model
	if v.DeletedAt.Valid || db.First(&m, v.ModelID).Error != nil ||
		m.OwnerID != d.owner() || m.Visibility != d.Visibility || m.Name != d.Name ||
		d.ModelID != 0 && v.ModelID != d.ModelID || v.Version != d.Version ||
		v.Size != d.Size || v.Source != d.Source || !slices.Equal(v.Files, d.Files) {
		return 0, ErrDenied
	}
	return v.ID, nil
}

func Plan(db *gorm.DB, d Delivery) (string, error) {
	if err := d.validate(); err != nil {
		return "", err
	}
	if d.TaskID == 0 {
		_, err := d.target(db)
		return "", err
	}
	id, err := Receipt(db, d)
	if err != nil {
		return "", err
	}
	if id == 0 {
		if _, err = d.target(db); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf(".models/task-%d", d.TaskID), nil
}

func Register(ctx context.Context, db *gorm.DB, d Delivery, collection string) (uint, error) {
	if d.TaskID == 0 || d.ApprovedBy == 0 || !d.Verified {
		return 0, ErrDenied
	}
	dest, err := Plan(db, d)
	if err != nil {
		return 0, err
	}
	if d.Destination != dest {
		return 0, ErrDenied
	}
	if id, err := Receipt(db, d); err != nil || id != 0 {
		return id, err
	}
	dir := filepath.Join(collection, dest)
	if err = verifyRoot(dir); err != nil {
		return 0, err
	}
	files, err := VerifyDirectory(ctx, dir, d.Files)
	if err != nil {
		return 0, ErrContent
	}
	if err = grantRead(dir); err != nil {
		return 0, ErrStorage
	}
	v := Version{Version: d.Version, TaskKey: filepath.Base(dir), Directory: filepath.Base(dir), Files: files, Size: d.Size, Source: d.Source, Training: d.Training, ReadyAt: time.Now().UTC()}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		m, err := d.target(tx)
		if err != nil {
			return err
		}
		if m.ID == 0 {
			if err = tx.Create(&m).Error; err != nil {
				return ErrConflict
			}
		}
		v.ModelID = m.ID
		if err = tx.Create(&v).Error; err != nil {
			return ErrConflict
		}
		return nil
	})
	if err != nil {
		if id, e := Receipt(db, d); e == nil && id != 0 {
			return id, nil
		}
		return 0, err
	}
	return v.ID, nil
}

func verifyRoot(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ErrStorage
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil || resolved != abs {
		return ErrStorage
	}
	info, err := os.Lstat(abs)
	if err != nil || !info.IsDir() {
		return ErrStorage
	}
	return nil
}

func (v Version) target(m Model) string {
	return fmt.Sprintf("/models/%s/%d/%d", m.Visibility, m.ID, v.ID)
}
