package instance

import "time"

// A run is bound to a single Docker generation and one detached exec.
// Only queued submissions retain command ciphertext, never plaintext.
type TrainingRun struct {
	// Only checkpoint publication updates this column. Lifecycle saves may hold stale rows.
	BestIndex       string      `json:"-" gorm:"->;type:text"`
	RetryOf         uint        `json:"retryOf,omitempty"`
	SubmittedAction string      `json:"submittedAction,omitempty" gorm:"size:16"`
	CommandDigest   string      `json:"-" gorm:"size:64"`
	DeferredCommand []byte      `json:"-"`
	Queue           *GPURequest `json:"queue,omitempty" gorm:"-"`
	OwnerSubject    string      `json:"-" gorm:"size:100"`
	Metadata        RunMetadata `json:"metadata" gorm:"type:text;serializer:json"`
	// NULL for manual registrations, including rows predating AutoMigrate.
	Submission      *string    `json:"-" gorm:"size:64;uniqueIndex"`
	RequestHash     string     `json:"-" gorm:"size:64"`
	Experiment      string     `json:"experiment,omitempty" gorm:"size:128"`
	Project         string     `json:"project,omitempty" gorm:"type:text"`
	Cards           int        `json:"cards,omitempty"`
	Minutes         int        `json:"minutes,omitempty"`
	Notification    string     `json:"notification,omitempty" gorm:"size:16"`
	Image           string     `json:"image,omitempty" gorm:"size:80"`
	ID              uint       `json:"id" gorm:"primaryKey"`
	Run             string     `json:"run" gorm:"size:36;uniqueIndex"`
	OwnerID         uint       `json:"-" gorm:"index"`
	OwnerUUID       string     `json:"-" gorm:"size:36"`
	SessionVersion  uint64     `json:"-"`
	InstanceID      uint       `json:"instanceId" gorm:"index"`
	NodeID          uint       `json:"-"`
	DirectoryID     uint       `json:"-"`
	Container       string     `json:"-"`
	Boot            string     `json:"-"`
	ExecID          string     `json:"-"`
	LaunchDevices   []string   `json:"-" gorm:"type:text;serializer:json"`
	LaunchAttempt   *time.Time `json:"-"`
	CreatedAt       time.Time  `json:"createdAt"`
	StartedAt       *time.Time `json:"startedAt"`
	FinishedAt      *time.Time `json:"finishedAt" gorm:"index"`
	Status          string     `json:"status" gorm:"size:16"`
	CancelRequested bool       `json:"cancelRequested"`
	Action          string     `json:"action" gorm:"size:16"`
	Result          string     `json:"result"`
	ActionFailed    bool       `json:"actionFailed"`
	Claimed         bool       `json:"-"`
	Notified        bool       `json:"-" gorm:"index"`
}
