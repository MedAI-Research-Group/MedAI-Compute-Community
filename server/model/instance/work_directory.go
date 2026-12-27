package instance

import (
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
)

type WorkDirectory struct {
	global.GVA_MODEL
	Name             string     `json:"name" gorm:"size:255;not null"`
	Path             string     `json:"-" gorm:"size:512;uniqueIndex;not null"`
	OwnerID          *uint      `json:"ownerId" gorm:"index"`
	RuntimeID        *int       `json:"-"` // nil for pre-isolation workspaces
	OwnerAssigned    bool       `json:"-"`
	NodeID           uint       `json:"nodeId"`
	IdleSince        *time.Time `json:"idleSince"`
	DiskBytes        *uint64    `json:"diskBytes"`
	MeasuredAt       *time.Time `json:"measuredAt" gorm:"index"`
	LastSuccessAt    *time.Time `json:"lastSuccessAt,omitempty"`
	MeasurementError string     `json:"measurementError,omitempty" gorm:"size:64"`
}

const (
	WorkCopyQueued    = "queued"
	WorkCopyRunning   = "running"
	WorkCopyCompleted = "completed"
	WorkCopyFailed    = "failed"
)

type WorkDirectoryCopy struct {
	global.GVA_MODEL
	SourceID        uint       `json:"sourceId" gorm:"index"`
	SourceName      string     `json:"sourceName" gorm:"size:255"`
	DestinationID   *uint      `json:"destinationId"`
	DestinationName string     `json:"destinationName" gorm:"size:255"`
	DestinationPath string     `json:"-" gorm:"size:512;uniqueIndex"`
	RequestedBy     uint       `json:"requestedBy"`
	RequesterName   string     `json:"requesterName" gorm:"size:255"`
	Status          string     `json:"status" gorm:"size:16;index"`
	Message         string     `json:"message,omitempty"`
	FinishedAt      *time.Time `json:"finishedAt"`
}
