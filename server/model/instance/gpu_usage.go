package instance

import "time"

// ActiveKey is NULL after release. The unique constraint prevents concurrent
// observations from opening two intervals for one assignment.
type GPUAllocation struct {
	OwnerSubject string `json:"-" gorm:"size:100"`
	WorkspaceID  string `json:"-" gorm:"size:128"`
	ID         uint
	InstanceID uint `gorm:"index"`
	OwnerID    uint `gorm:"index"`
	NodeID     uint
	Device     string     `gorm:"size:80"`
	StartedAt  time.Time  `gorm:"index"`
	ReleasedAt *time.Time `gorm:"index"`
	ObservedAt time.Time
	Pending    bool
	ActiveKey  *string `gorm:"size:128;uniqueIndex"`
}

type GPUReading struct {
	AllocationID uint      `gorm:"primaryKey;autoIncrement:false"`
	At           time.Time `gorm:"primaryKey"`
	Run          string    `gorm:"size:64"`
	Utilization  *float64
	Memory       *float64
}

type GPUReportGrant struct {
	ViewerID uint `json:"viewerId" gorm:"primaryKey;autoIncrement:false"`
	OwnerID  uint `json:"ownerId" gorm:"primaryKey;autoIncrement:false"`
}

// ExperimentGrant permits summaries only, independently of usage and approval.
type ExperimentGrant GPUReportGrant
