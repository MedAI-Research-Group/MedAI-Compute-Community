package instance

type ComputeAmounts struct {
	Instances int64 `json:"instances"`
	Running   int64 `json:"running"`
	CPU       int64 `json:"cpu"`
	MemoryGiB int64 `json:"memoryGiB"`
	GPU       int64 `json:"gpu"`
}

// Owner zero holds the default. A missing row inherits the default.
type ComputeQuota struct {
	OwnerID        uint `json:"ownerId" gorm:"primaryKey;autoIncrement:false"`
	ComputeAmounts `gorm:"embedded"`
}
