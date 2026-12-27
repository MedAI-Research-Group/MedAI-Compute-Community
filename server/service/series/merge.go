package series

import (
	"cmp"
	"slices"
)

// Merge combines pages of one run. Latest writer timestamp wins per split,
// metric and step. Equal timestamps prefer the last record read.
func Merge(pages ...[]Point) []Point {
	type key struct {
		split, metric string
		step          int64
	}
	m := map[key]Point{}
	for _, page := range pages {
		for _, p := range page {
			k := key{p.Split, p.Metric, p.Step}
			if p.Time >= m[k].Time {
				m[k] = p
			}
		}
	}
	out := make([]Point, 0, len(m))
	for _, p := range m {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b Point) int {
		return cmp.Or(cmp.Compare(a.Step, b.Step), cmp.Compare(a.Split, b.Split), cmp.Compare(a.Metric, b.Metric))
	})
	return out
}
