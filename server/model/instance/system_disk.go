package instance

// OwnerID zero stores the global default. A missing account row inherits it.
type SystemDiskLimit struct {
	OwnerID  uint  `gorm:"primaryKey;autoIncrement:false"`
	LimitGiB int64 `gorm:"column:limit_gib"`
}
