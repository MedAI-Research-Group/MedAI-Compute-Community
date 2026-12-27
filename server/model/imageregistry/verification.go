package imageregistry

import "time"

type Verification struct {
	Digest    string     `json:"digest"`
	Status    string     `json:"status"`
	Reason    string     `json:"reason"`
	Python    string     `json:"python"`
	CUDA      string     `json:"cuda"`
	PyTorch   string     `json:"pytorch"`
	MONAI     string     `json:"monai"`
	NodeID    uint       `json:"nodeId"`
	CheckedAt *time.Time `json:"checkedAt"`
}
