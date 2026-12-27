package instance

import "time"

type GPUGrant struct {
	ID         uint      `json:"id"`
	CreatedAt  time.Time `json:"createdAt"`
	OwnerID    uint      `json:"ownerId" gorm:"index"`
	InstanceID uint      `json:"instanceId"`
	Name       string    `json:"name" gorm:"size:255"`
	GPU        int64     `json:"gpu"`
	CPU        int64     `json:"cpu"`
	MemoryGiB  int64     `json:"memoryGiB"`
	Purpose    string    `json:"purpose" gorm:"size:1000"`
	StartsAt   time.Time `json:"startsAt"`
	EndsAt     time.Time `json:"endsAt" gorm:"index"`
	Status     string    `json:"status" gorm:"size:16;index"`
	Reminded   bool      `json:"-"`
	ReviewerID uint      `json:"reviewerId"`
	Reason     string    `json:"reason" gorm:"size:1000"`
}

type GPUGrantEvent struct {
	ID        uint      `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	Delivered bool      `json:"-"`
	ActorID   uint      `json:"actorId"`
	GrantID   uint      `json:"grantId" gorm:"index"`
	Action    string    `json:"action" gorm:"size:32"`
	Reason    string    `json:"reason" gorm:"type:text"`
}

// GPUGrantReviewer is independent of GPUReportGrant.
type GPUGrantReviewer struct {
	TeacherID uint `json:"teacherId" gorm:"primaryKey;autoIncrement:false"`
	MemberID  uint `json:"memberId" gorm:"primaryKey;autoIncrement:false"`
}
