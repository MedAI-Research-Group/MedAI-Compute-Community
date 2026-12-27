package instance

import "time"

// The revision also survives cancellation, preventing stale tabs from recreating a plan.
type ShutdownPlan struct {
	InstanceID   uint       `json:"instanceId" gorm:"primaryKey;autoIncrement:false"`
	OwnerID      uint       `json:"-"`
	RunKey       string     `json:"runKey"`
	Revision     string     `json:"revision"`
	At           time.Time  `json:"at" gorm:"index"`
	HardDeadline *time.Time `json:"hardDeadline,omitempty"`
	Interrupt    bool       `json:"interrupt"`
	Status       string     `json:"status" gorm:"index"`
	Reason       string     `json:"reason"`
	Reminded     bool       `json:"reminded"`
}
