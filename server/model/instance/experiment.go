package instance

// Written only by authenticated Pulse synchronization. One primary assignment
// per Compute identity. Absent or incomplete assignments are unclassified.
type ResearchBinding struct {
	OwnerUUID   string `gorm:"size:36;primaryKey"`
	WorkspaceID string `gorm:"size:128"`
	DirectionID string `gorm:"size:128"`
	Direction   string `gorm:"size:128"`
}

// RunMetadata contains only the member-visible snapshot. Never serialize an
// Instance, Docker inspect response, host path, or repository configuration.
type RunMetadata struct {
	Parameters  map[string]float64 `json:"parameters,omitempty"`
	CPU         int64              `json:"cpu,omitempty"`
	Memory      int64              `json:"memory,omitempty"`
	GPUCount    *int               `json:"gpuCount,omitempty"`
	Direction   string             `json:"direction,omitempty"`
	WorkspaceID string             `json:"workspaceId,omitempty"`
	DirectionID string             `json:"directionId,omitempty"`
	Commit      string             `json:"commit,omitempty"`
	Dirty       *bool              `json:"dirty,omitempty"`
	Datasets    []RunDataset       `json:"datasets"`
}

type RunDataset struct {
	Reference  string            `json:"reference"`
	Visibility DatasetVisibility `json:"visibility"`
	Version    string            `json:"version,omitempty"`
}
