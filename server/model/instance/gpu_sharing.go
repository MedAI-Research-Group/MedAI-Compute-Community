package instance

import "time"

// A complete set of rows enables ownership on a node. OwnerID zero is public.
type GPUOwnership struct {
	NodeID  uint   `gorm:"primaryKey;autoIncrement:false" json:"nodeId"`
	UUID    string `gorm:"primaryKey" json:"uuid"`
	OwnerID uint   `gorm:"index" json:"ownerId"`
	Version uint64 `json:"version"`
}

const GPURecallWindow = 15 * time.Minute

type GPURecall struct {
	ID          uint `gorm:"primaryKey"`
	NodeID      uint `gorm:"index"`
	UUID        string
	OwnerID     uint
	InstanceID  uint
	BorrowerID  uint
	ContainerID string
	Boot        string
	Status      string `gorm:"index"`
	CreatedAt   time.Time
	ExpiresAt   *time.Time
	FinishedAt  *time.Time
	ActiveKey   *string `gorm:"uniqueIndex"`
}

type GPUSharingEvent struct {
	HostAccount string    `json:"-" gorm:"not null;default:''"`
	ID          uint      `gorm:"primaryKey" json:"id"`
	Actor       uint      `json:"actor"`
	NodeID      uint      `json:"nodeId"`
	UUID        string    `json:"uuid"`
	InstanceID  uint      `json:"instanceId"`
	Action      string    `json:"action"`
	Result      string    `json:"result"`
	CreatedAt   time.Time `json:"createdAt"`
}
