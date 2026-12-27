package instance

import "github.com/google/uuid"

// SSHKey stores only the fingerprint. The client must prove possession during
// the signed first phase of SSH authentication.
type SSHKey struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	OwnerID        uint      `gorm:"index" json:"-"`
	AccountUUID    uuid.UUID `json:"-"`
	AuthorityID    uint      `json:"-"`
	ComputeRole    string    `gorm:"size:16" json:"-"`
	SessionVersion uint64    `json:"-"`
	Fingerprint    string    `gorm:"size:64;uniqueIndex" json:"fingerprint"`
}
