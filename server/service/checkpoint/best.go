package checkpoint

import (
	"errors"
	"math"
	"regexp"
	"slices"

	"github.com/flipped-aurora/gin-vue-admin/server/service/series"
)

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

var sourceName = regexp.MustCompile("^[a-zA-Z0-9_-]{1,48}$")

func Select(rule Rule, points []series.Point) (Selection, error) {
	var best Selection
	if !sourceName.MatchString(rule.Source) || !slices.Contains([]string{"loss", "dice", "iou", "accuracy", "lr"}, rule.Metric) ||
		(rule.Direction != "max" && rule.Direction != "min") || (rule.Split != "train" && rule.Split != "val") {
		return best, errors.New("请核对指标、划分、方向和来源名称")
	}
	rows := series.Merge(points)
	for _, p := range rows {
		if p.Split != rule.Split || p.Metric != rule.Metric {
			continue
		}
		if best.Time == 0 || p.Value == best.Value && p.Time < best.Time || rule.Direction == "max" && p.Value > best.Value || rule.Direction == "min" && p.Value < best.Value {
			best = Selection{Rule: rule, Step: p.Step, Time: p.Time, Value: p.Value}
		}
	}
	if best.Time == 0 {
		return best, errors.New("没有对应的指标样本")
	}
	for _, p := range rows {
		if p.Metric == "epoch" && p.Step == best.Step && (p.Split == rule.Split || p.Split == "train") &&
			p.Value >= 0 && p.Value <= 1<<53-1 && p.Value == math.Trunc(p.Value) {
			epoch := int64(p.Value)
			best.Epoch = &epoch
			if p.Split == rule.Split {
				break
			}
		}
	}
	return best, nil
}
