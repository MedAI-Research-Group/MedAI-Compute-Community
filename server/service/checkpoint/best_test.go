package checkpoint_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"syscall"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/service/checkpoint"
	"github.com/flipped-aurora/gin-vue-admin/server/service/series"
)

func TestSelect(t *testing.T) {
	points := []series.Point{
		{Metric: "dice", Split: "train", Step: 2, Time: 1, Value: 1},
		{Metric: "dice", Split: "val", Step: 2, Time: 15, Value: .9},
		{Metric: "dice", Split: "val", Step: 2, Time: 20, Value: .5},
		{Metric: "dice", Split: "val", Step: 1, Time: 30, Value: .5},
		{Metric: "dice", Split: "val", Step: 3, Time: 40, Value: .2},
		{Metric: "epoch", Split: "train", Step: 2, Time: 20, Value: 8},
		{Metric: "epoch", Split: "val", Step: 2, Time: 22, Value: 4.5},
	}
	rule := checkpoint.Rule{Metric: "dice", Split: "val", Direction: "max", Source: "weights"}
	best, err := checkpoint.Select(rule, points)
	if err != nil || best.Step != 2 || best.Value != .5 || best.Epoch == nil || *best.Epoch != 8 {
		t.Fatal(best, err)
	}
	rule.Direction = "min"
	best, err = checkpoint.Select(rule, points)
	if err != nil || best.Step != 3 || best.Epoch != nil {
		t.Fatal(best, err)
	}
	rule.Source = "../other"
	if _, err := checkpoint.Select(rule, points); err == nil {
		t.Fatal("unsafe source")
	}
}

func TestVerifiedCopy(t *testing.T) {
	header := `{"__metadata__":{"run":"abc","step":"2","version":"1"},"weight":{"dtype":"F32","shape":[1],"data_offsets":[0,4]}}`
	sample := func(h string) []byte {
		for len(h)%8 != 0 {
			h += " "
		}
		b := binary.LittleEndian.AppendUint64(nil, uint64(len(h)))
		return binary.LittleEndian.AppendUint32(append(b, h...), math.Float32bits(1.25))
	}
	data := sample(header)
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	var dst bytes.Buffer
	verify := func(w io.Writer, b []byte, hash, run string, step int64) error {
		return checkpoint.Copy(context.Background(), w, bytes.NewReader(b), int64(len(b)), hash, run, step)
	}
	if err := verify(&dst, data, digest, "abc", 2); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, dst.Bytes()) || math.Float32frombits(binary.LittleEndian.Uint32(dst.Bytes()[dst.Len()-4:])) != 1.25 {
		t.Fatal("reload")
	}
	// Exhaust space during the tensor payload, after a valid header.
	disk := &limitedDisk{remaining: len(data) - 1}
	if err := verify(disk, data, digest, "abc", 2); err != checkpoint.ErrStorage || disk.remaining != 0 {
		t.Fatal("partial model write must report storage failure", err)
	}
	if verify(io.Discard, data, digest, "xyz", 2) == nil || verify(io.Discard, data, digest, "abc", 1) == nil || verify(io.Discard, data[:len(data)-1], digest, "abc", 2) == nil {
		t.Fatal("identity or size")
	}
	for _, bad := range []string{"version", "shape", "data_offsets", "dtype"} {
		b := bytes.Replace(data, []byte(bad), bytes.Repeat([]byte("x"), len(bad)), 1)
		if verify(io.Discard, b, fmt.Sprintf("%x", sha256.Sum256(b)), "abc", 2) == nil {
			t.Fatal(bad)
		}
	}
	data[len(data)-1] ^= 1
	if verify(io.Discard, data, digest, "abc", 2) == nil {
		t.Fatal("checksum")
	}
}

type limitedDisk struct{ remaining int }

func (d *limitedDisk) Write(p []byte) (int, error) {
	n := min(len(p), d.remaining)
	d.remaining -= n
	if n < len(p) {
		return n, syscall.ENOSPC
	}
	return n, nil
}

type store map[string][]byte

func (s store) Open(name string) (io.ReadCloser, int64, error) {
	b, ok := s[name]
	if !ok {
		return nil, 0, io.EOF
	}
	return io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil
}
func (s store) Publish(name string, write func(io.Writer) error) error {
	var b bytes.Buffer
	if err := write(&b); err != nil {
		return err
	}
	if s["full"] != nil {
		return checkpoint.ErrStorage
	}
	s[name] = b.Bytes()
	return nil
}

func TestSaveAndRecover(t *testing.T) {
	ctx := context.Background()
	s := store{}
	choice := checkpoint.Selection{Rule: checkpoint.Rule{Source: "net", Split: "val", Direction: "max", Metric: "dice"}, Step: 2, Value: .5, Time: 10}
	input := "medai-abc.events/net-2.safetensors"
	header := `{"__metadata__":{"run":"abc","step":"2","version":"1"},"w":{"dtype":"I8","shape":[1],"data_offsets":[0,1]}}`
	s[input] = append(append(binary.LittleEndian.AppendUint64(nil, uint64(len(header))), header...), 42)
	if _, err := checkpoint.Save(ctx, s, "abc", choice, nil); err == nil {
		t.Fatal("incomplete")
	}
	s[input+".sha256"] = fmt.Appendf(nil, "%x", sha256.Sum256(s[input]))
	best, err := checkpoint.Save(ctx, s, "abc", choice, nil)
	if err != nil || !bytes.Equal(s[best.Path], s[input]) {
		t.Fatal(best, err)
	}
	delete(s, input)
	if again, err := checkpoint.Save(ctx, s, "abc", choice, best); err != checkpoint.ErrDuplicate || again != best {
		t.Fatal(again, err)
	}
	s["full"] = []byte{1}
	choice.Value = .7
	s[input] = bytes.Clone(s[best.Path])
	if got, err := checkpoint.Save(ctx, s, "abc", choice, best); err != checkpoint.ErrStorage || got != best {
		t.Fatal(got, err)
	}
	if err := checkpoint.Verify(ctx, s, *best); err != nil {
		t.Fatal(err)
	}
	s[best.Path][len(s[best.Path])-1]++
	if checkpoint.Verify(ctx, s, *best) == nil {
		t.Fatal("corrupted copy")
	}
}
