package checkpoint

import "errors"

// Keep previously recorded metadata readable for model versions and transfers.
type Rule struct {
	Metric    string `json:"metric"`
	Split     string `json:"split"`
	Direction string `json:"direction"`
	Source    string `json:"source"`
}

type Selection struct {
	Rule
	Step  int64   `json:"step"`
	Time  int64   `json:"time"`
	Value float64 `json:"value"`
	Epoch *int64  `json:"epoch,omitempty"`
}

type Index struct {
	Selection
	Run    string `json:"run"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

var ErrStorage = errors.New("无法写入模型副本")
