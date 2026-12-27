package instance

import (
	"time"

	"github.com/google/uuid"
)

// Notice is both the personal inbox entry and the durable delivery job.
type Notice struct {
	TrainingID uint       `json:"trainingId,omitempty"`
	ID         uint       `json:"id" gorm:"primaryKey"`
	OwnerID    uint       `json:"-" gorm:"uniqueIndex:idx_notice_event;index"`
	Kind       string     `json:"kind" gorm:"size:24;uniqueIndex:idx_notice_event"`
	Event      string     `json:"-" gorm:"size:64;uniqueIndex:idx_notice_event"`
	Message    string     `json:"message,omitempty" gorm:"type:text"`
	CreatedAt  time.Time  `json:"createdAt"`
	Status     string     `json:"status" gorm:"size:16;index:idx_notice_due"`
	Reason     string     `json:"reason,omitempty" gorm:"size:80"`
	Attempts   int        `json:"attempts"`
	NextAt     *time.Time `json:"nextAt,omitempty" gorm:"index:idx_notice_due"`
	DeliveryID string     `json:"-" gorm:"size:36"`
	BindingID  string     `json:"-" gorm:"size:36"`
	ChannelID  string     `json:"-" gorm:"size:36"`
}

type NoticeChannel struct {
	ID       uint `gorm:"primaryKey"`
	AppID    string
	Enabled  bool
	Revision string
}

type NoticeBinding struct {
	OwnerID        uint `gorm:"primaryKey;autoIncrement:false"`
	AccountUUID    uuid.UUID
	AuthorityID    uint
	ComputeRole    string
	SessionVersion uint64
	AppID          string
	OpenID         *string `gorm:"size:128;uniqueIndex"`
	Revision       string
	Kinds          string
	State          string
	Verifier       string
	ExpiresAt      time.Time
}
