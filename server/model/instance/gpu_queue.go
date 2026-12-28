package instance

import "time"

// Index is the host label shown to the user. Key detects a different physical
// card appearing at that index without publishing the hardware UUID.
type GPUChoice struct {
	Index int    `json:"index"`
	Key   string `json:"key"`
}

type GPURequest struct {
	GPUChoices       []GPUChoice `gorm:"type:text;serializer:json" json:"gpuChoices,omitempty"`
	IdleCandidate    string      `json:"-" gorm:"size:64"`
	IdleAllocation   uint        `json:"-"`
	IdleDecision     string      `json:"-" gorm:"size:64"`
	IdleClaim        *uint       `json:"-" gorm:"uniqueIndex"`
	OwnerSubject     string      `json:"-" gorm:"size:100"`
	WorkspaceID      string      `json:"-" gorm:"size:128"`
	TrainingWaitlist bool        `json:"-"`

	TrainingRunID  uint           `json:"trainingRunId,omitempty" gorm:"index"`
	ID             uint           `json:"id"`
	Version        uint           `json:"version"`
	OwnerID        uint           `json:"-" gorm:"index"`
	OwnerUUID      string         `json:"-"`
	SessionVersion uint64         `json:"-"`
	InstanceID     uint           `json:"instanceId" gorm:"index"`
	NodeID         uint           `json:"nodeId" gorm:"index"`
	GPUs           int64          `json:"gpus" gorm:"column:gpus"`
	Status         string         `json:"status" gorm:"index"`
	CreatedAt      time.Time      `json:"createdAt"`
	StartsAt       *time.Time     `json:"startsAt"`
	EndsAt         *time.Time     `json:"endsAt"`
	HeldAt         *time.Time     `json:"heldAt"`
	Deadline       *time.Time     `json:"deadline"`
	FinishedAt     *time.Time     `json:"finishedAt"`
	AutoStart      bool           `json:"autoStart"`
	AllowBorrow    bool           `json:"allowBorrow"`
	AllowSwitch    bool           `json:"allowSwitch"`
	Reason         string         `json:"reason"`
	Priority       bool           `json:"-"`
	OriginalCID    string         `json:"-"`
	OriginalRun    string         `json:"-"`
	Extra          ComputeAmounts `json:"-" gorm:"serializer:json"`
	Mine           bool           `json:"mine" gorm:"-"`
	ShortJob       bool           `json:"shortJob"`
	Position       int            `json:"position" gorm:"-"`
	Ahead          int            `json:"ahead" gorm:"-"`
}

type GPUQueuePolicy struct {
	ID            uint  `json:"-"`
	FairHours     int   `json:"fairHours"`
	StarveMinutes int   `json:"starveMinutes"`
	MaxRenewals   *int  `json:"maxRenewals"`
	MaxCards      int64 `json:"maxCards"`
}

// Keep an idempotency receipt even after a request leaves the active queue.
type QueueCommand struct {
	ID             uint
	Actor          uint   `gorm:"uniqueIndex:queue_command_key"`
	RequestID      string `gorm:"size:100;uniqueIndex:queue_command_key"`
	Fingerprint    string
	Target         uint
	Action, Reason string
	CreatedAt      time.Time
}
