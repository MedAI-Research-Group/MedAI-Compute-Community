package experimentexport

import (
	"encoding/csv"
	"io"
	"strconv"
	"strings"
	"unicode"
)

type CSV struct {
	w   *csv.Writer
	err error
}

func NewCSV(dst io.Writer) *CSV {
	c := &CSV{w: csv.NewWriter(dst)}
	c.w.UseCRLF = true
	c.row("run", "experiment", "source", "metric", "unit", "split", "step", "gpu_ordinal", "unix_ms", "value", "warning")
	return c
}

func (c *CSV) row(fields ...string) {
	if c.err == nil {
		c.err = c.w.Write(fields)
	}
}

func safeCell(s string) string {
	trimmed := strings.TrimLeftFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
	if strings.ContainsAny(s, "\r\n\t") || strings.IndexAny(trimmed, "=+-@＝＋－＠") == 0 {
		return "'" + s
	}
	return s
}

func Unit(metric string) string {
	switch metric {
	case "dice", "iou", "accuracy":
		return "ratio"
	case "gpu":
		return "percent"
	case "epoch":
		return "count"
	default:
		return "dimensionless"
	}
}

// Only experiment names are free text. Other columns are canonical IDs,
// platform labels, parsed numbers or fixed warnings.
func (c *CSV) Sample(run, name, metric, split, step, card string, ms int64, value string) {
	source := "TensorBoard"
	if metric == "gpu" {
		source = "Compute"
	}
	c.row(run, safeCell(name), source, metric, Unit(metric), split, step, card, strconv.FormatInt(ms, 10), value, "")
}
func (c *CSV) Warning(run, name, msg string) {
	c.row(run, safeCell(name), "Compute", "", "", "", "", "", "", "", safeCell(msg))
}
func (c *CSV) Finish() error {
	c.w.Flush()
	if c.err != nil {
		return c.err
	}
	return c.w.Error()
}
