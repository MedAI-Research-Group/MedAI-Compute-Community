package instance

type StorageLimit struct {
	Kind     string `gorm:"primaryKey;size:16"`
	OwnerID  uint   `gorm:"primaryKey;autoIncrement:false"`
	LimitGiB int64  `gorm:"column:limit_gib"`
}
