package series_test

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"math"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/service/series"
)

// A synthetic TensorBoard Event with one Summary.Value.
func record(step byte, tag string, value float32) []byte {
	v := append([]byte{10, byte(len(tag))}, tag...)
	v = binary.LittleEndian.AppendUint32(append(v, 21), math.Float32bits(value))
	b := binary.LittleEndian.AppendUint64([]byte{9}, math.Float64bits(1700000000.5))
	b = append(b, 16, step, 42, byte(len(v)+2), 10, byte(len(v)))
	b = append(b, v...)
	return append(frame(binary.LittleEndian.AppendUint64(nil, uint64(len(b)))), frame(b)...)
}
func frame(data []byte) []byte {
	c := crc32.Checksum(data, crc32.MakeTable(crc32.Castagnoli))
	return binary.LittleEndian.AppendUint32(data, (c>>15|c<<17)+0xa282ead8)
}

func TestTrainingScalars(t *testing.T) {
	for tag, want := range map[string]string{"Loss/train": "train/loss", "val_dice": "val/dice", "validation/IoU": "val/iou", "train/acc": "train/accuracy", "learning_rate": "train/lr", "epoch": "train/epoch"} {
		b := record(7, tag, .25)
		page := series.Read(bytes.NewReader(b), int64(len(b)), 0)
		if len(page.Points) != 1 {
			t.Fatal(tag, page)
		}
		p := page.Points[0]
		if p.Split+"/"+p.Metric != want || p.Step != 7 || p.Value != .25 || p.Time != 1700000000500 {
			t.Fatal(tag, p)
		}
	}
}

func TestResumeAfterPartialWriteAndReplayedSteps(t *testing.T) {
	b := record(9, "loss", 1)
	first := len(b)
	b = append(b, record(2, "loss", 2)...)
	b = append(b, record(9, "loss", 3)...)
	a := series.Read(bytes.NewReader(b[:first+14]), int64(first+14), 0)
	if a.Offset != int64(first) || a.Warning == "" {
		t.Fatal(a)
	}
	next := series.Read(bytes.NewReader(b), int64(len(b)), a.Offset)
	got := series.Merge(a.Points, next.Points)
	if len(got) != 2 || got[0].Step != 2 || got[1].Value != 3 {
		t.Fatal(got)
	}
	b[len(b)-1] ^= 1
	if bad := series.Read(bytes.NewReader(b), int64(len(b)), 0); bad.Warning == "" || len(bad.Points) != 2 {
		t.Fatal(bad)
	}
}

func TestPagedTensorScalars(t *testing.T) {
	// TensorProto DT_FLOAT scalar, tensor_content little-endian 0.5.
	v := []byte{10, 4, 'l', 'o', 's', 's', 66, 10, 8, 1, 18, 0, 34, 4, 0, 0, 0, 63}
	b := binary.LittleEndian.AppendUint64([]byte{9}, math.Float64bits(1700000000))
	b = append(b, 42, byte(len(v)+2), 10, byte(len(v)))
	b = append(b, v...)
	data := bytes.Repeat(append(frame(binary.LittleEndian.AppendUint64(nil, uint64(len(b)))), frame(b)...), 4097)
	page := series.Read(bytes.NewReader(data), int64(len(data)), 0)
	if !page.More || len(page.Points) != 4096 || page.Points[0].Value != .5 {
		t.Fatal(page.More, len(page.Points))
	}
}
