package instance

import "time"

type IdlePolicy struct {
	ID            uint   `json:"-"`
	AutoRelease   bool   `json:"autoRelease"`
	AutoStop      bool   `json:"autoStop" gorm:"default:false"`
	WindowMinutes int    `json:"windowMinutes"`
	IdleMinutes   int    `json:"idleMinutes"`
	GraceMinutes  int    `json:"graceMinutes"`
	ExemptIDs     []uint `json:"exemptIds" gorm:"type:text;serializer:json"`
}

type ActivitySample struct {
	At        time.Time `json:"at"`
	Run       string    `json:"run"`
	CPUTime   *uint64   `json:"cpuTime"`
	CPU       *float64  `json:"cpu"`
	GPU       *float64  `json:"gpu"`
	GPUState  string    `json:"gpuState"`
	GPUMemory *float64  `json:"gpuMemory"`
	IO        *uint64   `json:"io"`
	Tasks     *bool     `json:"tasks"`
	Editor    bool      `json:"editor"`
	Sessions  int       `json:"sessions"`
}

type Activity struct {
	Renewals    int              `json:"-"`
	RenewedRun  string           `json:"-"`
	InstanceID  uint             `json:"instanceId" gorm:"primaryKey;autoIncrement:false"`
	OwnerID     uint             `json:"ownerId"`
	ContainerID string           `json:"-"`
	LastUsed    *time.Time       `json:"lastUsed"`
	QuietSince  *time.Time       `json:"quietSince"`
	Delivered   bool             `json:"-"`
	NotifiedAt  *time.Time       `json:"notifiedAt"`
	Round       string           `json:"round"`
	Reason      string           `json:"reason"`
	History     []ActivitySample `json:"history" gorm:"type:text;serializer:json"`
}
