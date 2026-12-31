package instance

import (
	"time"

	"gorm.io/gorm"
)

type Dataset struct {
	ID          uint              `json:"id"`
	OwnerID     uint              `json:"-" gorm:"uniqueIndex:dataset_name"`
	Visibility  DatasetVisibility `json:"visibility" gorm:"size:16;uniqueIndex:dataset_name"`
	Name        string            `json:"name" gorm:"size:160;uniqueIndex:dataset_name"`
	Description string            `json:"description"`
	// A public copy can only receive subsequent releases from the same dataset.
	OriginID   uint `json:"-"`
	LastNumber uint `json:"lastNumber"`
}

type DatasetFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// A version becomes visible only after verification. Tombstones prevent an
// old transfer receipt from recreating content the owner already deleted.
type DatasetVersion struct {
	ID        uint `json:"id" gorm:"primaryKey;autoIncrement:false"`
	DatasetID uint `json:"datasetId" gorm:"uniqueIndex:live_dataset_number"`
	Number    uint `json:"number" gorm:"uniqueIndex:live_dataset_number"`
	// Zero for live versions, the receipt ID for tombstones. An independent
	// re-publication can reuse a released number but never its old reference.
	RetiredID  uint              `json:"-" gorm:"not null;default:0;uniqueIndex:live_dataset_number"`
	Visibility DatasetVisibility `json:"visibility" gorm:"size:16"`
	OwnerID    uint              `json:"-"`
	Size       int64             `json:"size"`
	FileCount  int               `json:"fileCount"`
	Digest     string            `json:"digest"`
	Manifest   []DatasetFile     `json:"-" gorm:"serializer:json;type:text"`
	// Operator-registered public directories retain their upstream manifest on disk.
	InPlacePath      string         `json:"-"`
	InPlaceDiskBytes uint64         `json:"-"`
	Storage          string         `json:"storage,omitempty" gorm:"size:8;not null;default:hdd"`
	StorageMove      string         `json:"storageMove,omitempty" gorm:"size:16;not null;default:''"`
	StorageError     string         `json:"storageError,omitempty" gorm:"size:180"`
	StorageToken     string         `json:"-" gorm:"size:36"`
	StorageDest      uint64         `json:"-"`
	StorageSource    uint64         `json:"-"`
	ReadyAt          time.Time      `json:"readyAt"`
	DeletedAt        gorm.DeletedAt `json:"-"`
}

type DatasetReview struct {
	ID              uint      `json:"id"`
	OwnerID         uint      `json:"-" gorm:"index"`
	DatasetID       uint      `json:"datasetId"`
	VersionID       uint      `json:"versionId" gorm:"index"`
	Name            string    `json:"name"`
	Number          uint      `json:"number"`
	Source          string    `json:"source"`
	License         string    `json:"license"`
	Purpose         string    `json:"purpose"`
	Restrictions    string    `json:"restrictions"`
	Status          string    `json:"status" gorm:"size:16"`
	Reason          string    `json:"reason"`
	ReviewerID      uint      `json:"-"`
	PublicVersionID uint      `json:"publicVersionId,omitempty"`
	MoveOnPublish   bool      `json:"moveOnPublish"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}
