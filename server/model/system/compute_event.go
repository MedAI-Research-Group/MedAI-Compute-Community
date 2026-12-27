package system

// ComputeEvent exposes only structured metadata, never the raw operation record.
type ComputeEvent struct {
	RequestID  string `json:"requestId" gorm:"size:36;index"`
	ActorID    uint   `json:"actorId" gorm:"index"`
	ActorKind  string `json:"actorKind" gorm:"size:16"`
	OwnerID    uint   `json:"ownerId" gorm:"index"`
	InstanceID uint   `json:"instanceId" gorm:"index"`
	Target     string `json:"target" gorm:"size:160"`
	Action     string `json:"action" gorm:"size:64;index"`
	Result     string `json:"result" gorm:"size:16;index"`
	Reason     string `json:"reason" gorm:"size:64"`
	Policy     string `json:"policy" gorm:"size:64"`
}
