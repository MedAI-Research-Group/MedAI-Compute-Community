package instance

import (
	"slices"
	"strconv"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"gorm.io/gorm"
)

type TrainingTotals struct {
	Direction   string  `json:"direction"`
	Running     int     `json:"running"`
	Success     int     `json:"success"`
	Failed      int     `json:"failed"`
	Cancelled   int     `json:"cancelled"`
	Interrupted int     `json:"interrupted"`
	Unknown     int     `json:"unknown"`
	CardHours   float64 `json:"cardHours"`
	Missing     int     `json:"missing"`
}

type TrainingDetail struct {
	Run        string     `json:"run"`
	OwnerID    uint       `json:"ownerId"`
	NodeID     uint       `json:"nodeId"`
	Devices    []string   `json:"devices"`
	Direction  string     `json:"direction"`
	Status     string     `json:"status"`
	StartedAt  *time.Time `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
	CardHours  *float64   `json:"cardHours"`
}

type TrainingProgress struct {
	Total  TrainingTotals   `json:"total"`
	Groups []TrainingTotals `json:"groups"`
	Runs   []TrainingDetail `json:"runs"`
}

const overlapOnly = "跨期（仅计卡时）"

func (t *TrainingTotals) add(row TrainingDetail) {
	switch row.Status {
	case overlapOnly: // The outcome belongs to the finishing period.
	case "运行中":
		t.Running++
	case "成功":
		t.Success++
	case "失败":
		t.Failed++
	case "取消":
		t.Cancelled++
	case "中断":
		t.Interrupted++
	default:
		t.Unknown++
	}
	if row.CardHours != nil {
		t.CardHours += *row.CardHours
	} else {
		t.Missing++
	}
}

// TrainingRun.run is unique. Read each batch once, without joining device
// allocations or attempts, and project only the mentor-visible fields.
func trainingProgress(q *gorm.DB, f UsageFilter) (*TrainingProgress, error) {
	out := &TrainingProgress{Groups: []TrainingTotals{}, Runs: []TrainingDetail{}}
	if f.Node != 0 {
		q = q.Where("node_id = ?", f.Node)
	}
	if !f.Admin {
		accounts := q.Session(&gorm.Session{NewDB: true}).Model(&system.SysUser{}).Select("id").Where("id = training_runs.owner_id AND enable = 1 AND pulse_disabled = ?", false)
		if f.Subjects != nil {
			if f.Workspace == 0 {
				return out, nil
			}
			accounts = accounts.Where("external_sub = training_runs.owner_subject AND external_sub IN ?", f.Subjects)
		} else {
			accounts = accounts.Where("external_sub IS NULL AND uuid = training_runs.owner_uuid")
		}
		q = q.Where("EXISTS (?)", accounts)
	}
	var runs []model.TrainingRun
	err := q.Select("run,owner_id,node_id,launch_devices,metadata,status,started_at,finished_at").
		Where(`((finished_at IS NULL AND status IN ?) OR
            (finished_at >= ? AND (finished_at < ? OR started_at < ?)))`,
			[]string{"running", "unknown"}, f.From.Local(), f.To.Local(), f.To.Local()).
		Order("finished_at IS NULL DESC, finished_at DESC, run").Find(&runs).Error
	if err != nil {
		return nil, err
	}
	groups := map[string]int{}
	for _, r := range runs {
		if !f.Admin && f.Subjects != nil && r.Metadata.WorkspaceID != strconv.FormatUint(uint64(f.Workspace), 10) {
			continue
		}
		if f.Device != "" && !slices.Contains(r.LaunchDevices, f.Device) {
			continue
		}
		direction := r.Metadata.Direction
		if direction == "" || r.Metadata.DirectionID == "" {
			direction = "未归类"
		}
		if f.Direction != "" && direction != f.Direction {
			continue
		}
		row := TrainingDetail{Run: r.Run, OwnerID: r.OwnerID, NodeID: r.NodeID, Devices: r.LaunchDevices, Direction: direction, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, Status: "待核对"}
		end := f.To
		if r.FinishedAt != nil {
			end = *r.FinishedAt
			if label := trainingLabels[r.Status]; label != "" {
				row.Status = label
			}
		} else if r.Status == "running" {
			row.Status = "运行中"
		}
		if row.Status != "待核对" && r.StartedAt != nil && r.LaunchDevices != nil {
			cards := len(r.LaunchDevices)
			if f.Device != "" {
				cards = 1
			}
			hours := float64(cards) * overlapHours(*r.StartedAt, end, f.From, f.To)
			row.CardHours = &hours
		}
		if r.FinishedAt != nil && !r.FinishedAt.Before(f.To) {
			row.Status = overlapOnly
		}
		i, ok := groups[direction]
		if !ok {
			i = len(out.Groups)
			groups[direction] = i
			out.Groups = append(out.Groups, TrainingTotals{Direction: direction})
		}
		out.Groups[i].add(row)
		out.Total.add(row)
		out.Runs = append(out.Runs, row)
	}
	return out, nil
}
