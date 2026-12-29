package instance

import "time"

// GPUControl survives manager restarts. Only an explicitly reconciled attempt
// may clear a checking hold. Manual isolation outlives engine generations.
type GPUControl struct {
	NodeID              uint   `gorm:"primaryKey;autoIncrement:false"`
	UUID                string `gorm:"primaryKey;size:40"`
	RequestsPaused      bool   `gorm:"not null;default:false"`
	Isolated            bool
	Reason              string
	Probe               string
	Attempt             string
	StartedAt           time.Time
	VerifiedAttempt     string
	Failure             string
	ConsecutiveFailures int
}

type GPUControlEvent struct {
	ID        uint
	CreatedAt time.Time
	NodeID    uint
	UUID      string
	Actor     uint
	Action    string
	Reason    string
	Attempt   string
	Result    string
}
