package instance

import "time"

// OwnerID zero is reserved for the single platform-wide public library.
type StorageSnapshot struct {
	OwnerSubject string `json:"-" gorm:"size:100"`
	WorkspaceID  string `json:"-" gorm:"size:128"`
	Day          string `gorm:"size:10;primaryKey"`
	Kind         string `gorm:"size:12;primaryKey"`
	OwnerID      uint   `gorm:"primaryKey;autoIncrement:false"`
	SampledAt    time.Time
	UsedBytes    *int64
	IdleBytes    int64
	LimitGiB     *int64 `gorm:"column:limit_gib"`
	Enforced     bool
}
