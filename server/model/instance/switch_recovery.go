package instance

// SwitchHandoff exists only until a verified publication or a safe rollback.
// The instance row retains the original specification and binding throughout.
type SwitchHandoff struct {
	InstanceID      uint `gorm:"primaryKey;autoIncrement:false"`
	NodeID          int64
	UserID          int64
	WorkDirectoryID uint
	SourceID        string `gorm:"size:64"`
	CandidateName   string `gorm:"size:100;uniqueIndex"`
	CandidateID     string `gorm:"size:64"`
	StartRequested  bool
}
