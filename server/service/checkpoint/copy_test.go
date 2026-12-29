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
)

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
