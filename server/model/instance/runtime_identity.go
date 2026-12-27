package instance

// RuntimeIdentity is retained even after account and instance deletion.
type RuntimeIdentity struct {
	OwnerID     uint   `gorm:"primaryKey;autoIncrement:false"`
	AccountUUID string `gorm:"size:36;uniqueIndex;not null"`
	UnixID      int    `gorm:"uniqueIndex;not null"`
}
