package checkpoint

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"unicode/utf8"
)

var invalid = errors.New("检查点损坏、未写完或张量格式不受支持")

// Copy streams a single Safetensors file into unpublished storage. The digest
// must come from the writer's completion marker or the persisted model index.
func Copy(ctx context.Context, dst io.Writer, src io.Reader, size int64, digest, run string, step int64) error {
	var prefix [8]byte
	if _, err := io.ReadFull(src, prefix[:]); err != nil {
		return invalid
	}
	n := binary.LittleEndian.Uint64(prefix[:])
	if n == 0 || n > 8<<20 || int64(n)+8 >= size {
		return invalid
	}
	header := make([]byte, n)
	if _, err := io.ReadFull(src, header); err != nil {
		return invalid
	}
	remaining := size - int64(n) - 8
	if err := validate(header, remaining, run, step); err != nil {
		return err
	}
	sum := sha256.New()
	out := io.MultiWriter(dst, sum)
	if _, err := out.Write(prefix[:]); err != nil {
		return ErrStorage
	}
	if _, err := out.Write(header); err != nil {
		return ErrStorage
	}
	buf := make([]byte, 128<<10)
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		part := buf[:min(remaining, int64(len(buf)))]
		if _, err := io.ReadFull(src, part); err != nil {
			return invalid
		}
		if _, err := out.Write(part); err != nil {
			return ErrStorage
		}
		remaining -= int64(len(part))
	}
	if n, err := src.Read(buf[:1]); n != 0 || err != io.EOF || fmt.Sprintf("%x", sum.Sum(nil)) != digest {
		return errors.New("检查点 SHA-256 不匹配或文件仍在写入")
	}
	return nil
}

type tensor struct {
	Dtype   string  `json:"dtype"`
	Shape   []int64 `json:"shape"`
	Offsets []int64 `json:"data_offsets"`
}

var widths = map[string]int64{"F64": 8, "I64": 8, "U64": 8, "F32": 4, "I32": 4, "U32": 4, "F16": 2, "BF16": 2, "I16": 2, "U16": 2, "I8": 1, "U8": 1, "BOOL": 1}

// Reject ambiguous keys, including inside tensor descriptors and metadata.
func unique(d *json.Decoder, depth int) bool {
	if depth > 3 {
		return false
	}
	v, err := d.Token()
	if err != nil || v == nil {
		return false
	}
	switch v {
	case json.Delim('{'):
		keys := map[string]bool{}
		for d.More() {
			k, err := d.Token()
			name, ok := k.(string)
			if err != nil || !ok || keys[name] || !unique(d, depth+1) {
				return false
			}
			keys[name] = true
		}
	case json.Delim('['):
		for d.More() {
			if !unique(d, depth+1) {
				return false
			}
		}
	default:
		return true
	}
	_, err = d.Token()
	return err == nil
}

func validate(header []byte, size int64, run string, step int64) error {
	var entries map[string]json.RawMessage
	if header[0] != '{' || !utf8.Valid(header) || !unique(json.NewDecoder(bytes.NewReader(header)), 0) || json.Unmarshal(header, &entries) != nil {
		return invalid
	}
	var meta map[string]string
	if json.Unmarshal(entries["__metadata__"], &meta) != nil || meta["run"] != run || meta["step"] != strconv.FormatInt(step, 10) || meta["version"] != "1" {
		return errors.New("检查点运行、步数或版本不匹配")
	}
	delete(entries, "__metadata__")
	var spans [][]int64
	for _, raw := range entries {
		var t tensor
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || len(fields) != 3 || fields["dtype"] == nil || fields["shape"] == nil || fields["data_offsets"] == nil || json.Unmarshal(raw, &t) != nil || len(t.Offsets) != 2 || t.Shape == nil {
			return invalid
		}
		length := widths[t.Dtype]
		if length == 0 {
			return invalid
		}
		for _, dim := range t.Shape {
			if dim <= 0 || length > size/dim {
				return invalid
			}
			length *= dim
		}
		if t.Offsets[0] < 0 || t.Offsets[1] > size || t.Offsets[1]-t.Offsets[0] != length {
			return invalid
		}
		spans = append(spans, t.Offsets)
	}
	slices.SortFunc(spans, func(a, b []int64) int { return cmp.Compare(a[0], b[0]) })
	var offset int64
	for _, span := range spans {
		if span[0] != offset {
			return invalid
		}
		offset = span[1]
	}
	if offset != size {
		return invalid
	}
	return nil
}
