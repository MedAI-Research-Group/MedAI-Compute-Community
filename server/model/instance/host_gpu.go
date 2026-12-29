package instance

import "time"

// A host reservation is independent of ownership, borrowing and queue grants.
// No row means the host has no claim. Only a verified sample can expire a row.
type HostGPUHold struct {
	UUID        string `gorm:"primaryKey"`
	Account     string `gorm:"not null;default:scj"`
	NodeID      uint
	InstanceID  uint
	ContainerID string
	Run         string
	CreatedAt   time.Time
	Phase       string
	Reason      string
	Until       time.Time
	SampledAt   time.Time
}
