// Package series reads TensorBoard scalar events from bounded TFRecord pages.
package series

import (
	"encoding/binary"
	"hash/crc32"
	"io"
	"math"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
)

type Point struct {
	Metric string  `json:"metric"`
	Split  string  `json:"split"`
	Step   int64   `json:"step"`
	Time   int64   `json:"time"` // Unix milliseconds
	Value  float64 `json:"value"`
}

type Page struct {
	Points  []Point
	Offset  int64
	Warning string
	More    bool
}

var table = crc32.MakeTable(crc32.Castagnoli)

func valid(b []byte) bool {
	n := len(b) - 4
	crc := crc32.Checksum(b[:n], table)
	return (crc>>15|crc<<17)+0xa282ead8 == binary.LittleEndian.Uint32(b[n:])
}

func Read(r io.ReaderAt, size, offset int64) Page {
	p := Page{Offset: offset}
	for p.Offset < size {
		if len(p.Points) >= 4096 || p.Offset-offset >= 8<<20 {
			p.More = true
			break
		}
		var h [12]byte
		if _, err := r.ReadAt(h[:], p.Offset); err != nil || !valid(h[:]) {
			p.Warning = "事件头不完整或校验失败"
			break
		}
		n := binary.LittleEndian.Uint64(h[:])
		if n > 8<<20 {
			p.Warning = "事件过大"
			break
		}
		b := make([]byte, n+4)
		if _, err := r.ReadAt(b, p.Offset+12); err != nil || !valid(b) {
			p.Warning = "事件未写完或校验失败"
			break
		}
		batch := event(b[:n])
		if len(batch) > 4096 {
			p.Warning = "单事件标量过多"
			break
		}
		p.Points = append(p.Points, batch...)
		p.Offset += int64(n) + 16
	}
	return p
}

// Only visit the fields used by Event, Summary and Summary.Value.
func fields(b []byte, visit func(protowire.Number, protowire.Type, []byte)) bool {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 || typ == protowire.StartGroupType {
			return false
		}
		b = b[n:]
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return false
		}
		v := b[:m]
		if typ == protowire.BytesType {
			v, _ = protowire.ConsumeBytes(v)
		}
		visit(num, typ, v)
		b = b[m:]
	}
	return true
}

func event(b []byte) []Point {
	var step int64
	var wall float64
	var summary []byte
	ok := fields(b, func(n protowire.Number, t protowire.Type, v []byte) {
		switch {
		case n == 1 && t == protowire.Fixed64Type:
			wall = math.Float64frombits(binary.LittleEndian.Uint64(v))
		case n == 2 && t == protowire.VarintType:
			s, _ := protowire.ConsumeVarint(v)
			step = int64(s)
		case n == 5 && t == protowire.BytesType:
			summary = v
		}
	})
	if !ok || step < 0 || step > 1<<53-1 || !(wall > 0 && wall < 253402300800) {
		return nil
	}
	var points []Point
	if !fields(summary, func(n protowire.Number, t protowire.Type, v []byte) {
		if len(points) > 4096 || n != 1 || t != protowire.BytesType {
			return
		}
		var tag string
		value := math.NaN()
		ok := fields(v, func(k protowire.Number, kind protowire.Type, data []byte) {
			if k == 1 && kind == protowire.BytesType && len(data) <= 128 {
				tag = string(data)
			}
			if k == 8 && kind == protowire.BytesType {
				value = tensor(data)
			}
			if k == 2 && kind == protowire.Fixed32Type {
				value = float64(math.Float32frombits(binary.LittleEndian.Uint32(data)))
			}
		})
		metric, split := label(tag)
		if ok && metric != "" && !math.IsNaN(value) && !math.IsInf(value, 0) {
			points = append(points, Point{metric, split, step, int64(wall * 1000), value})
		}
	}) {
		return nil
	}
	return points
}

var separators = strings.NewReplacer("/", "_", "-", "_", ".", "_")

func label(tag string) (string, string) {
	s := separators.Replace(strings.ToLower(tag))
	split := "train"
	for _, prefix := range []string{"validation", "valid", "val", "train", "training"} {
		if strings.HasPrefix(s, prefix+"_") || strings.HasSuffix(s, "_"+prefix) {
			if prefix[0] == 'v' {
				split = "val"
			}
			s = strings.TrimPrefix(strings.TrimSuffix(s, "_"+prefix), prefix+"_")
			break
		}
	}
	switch s {
	case "loss", "dice", "iou", "accuracy", "lr", "epoch":
		return s, split
	case "acc":
		return "accuracy", split
	case "learning_rate":
		return "lr", split
	case "dice_score":
		return "dice", split
	}
	return "", ""
}

func tensor(b []byte) float64 {
	var dtype uint64
	var raw []byte
	scalar := true
	ok := fields(b, func(n protowire.Number, t protowire.Type, v []byte) {
		switch {
		case n == 1 && t == protowire.VarintType:
			dtype, _ = protowire.ConsumeVarint(v)
		case n == 2 && len(v) != 0:
			scalar = false
		case n == 4 && t == protowire.BytesType, n == 5 && (t == protowire.BytesType || t == protowire.Fixed32Type), n == 6 && (t == protowire.BytesType || t == protowire.Fixed64Type):
			raw = v
		}
	})
	if ok && scalar {
		if dtype == 1 && len(raw) == 4 {
			return float64(math.Float32frombits(binary.LittleEndian.Uint32(raw)))
		}
		if dtype == 2 && len(raw) == 8 {
			return math.Float64frombits(binary.LittleEndian.Uint64(raw))
		}
	}
	return math.NaN()
}
