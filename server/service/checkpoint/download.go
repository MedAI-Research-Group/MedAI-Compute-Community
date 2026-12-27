package checkpoint

import (
	"context"
	"crypto/sha256"
	"io"
)

type segment struct {
	n      int
	digest [sha256.Size]byte
}
type manifest []segment

func (m *manifest) Write(p []byte) (int, error) {
	*m = append(*m, segment{len(p), sha256.Sum256(p)})
	return len(p), nil
}

type download struct {
	ctx       context.Context
	src       io.Reader
	remaining manifest
	buf       []byte
	pending   []byte
}

// Download checks the complete header, length and digest before exposing any
// bytes. A pinned descriptor survives renames but not in-place edits, so also
// check each block against that verified pass before releasing it.
func Download(ctx context.Context, src io.ReadSeeker, b Index) (io.Reader, error) {
	var blocks manifest
	if err := Copy(ctx, &blocks, src, b.Size, b.SHA256, b.Run, b.Step); err != nil {
		return nil, err
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return &download{ctx: ctx, src: src, remaining: blocks}, nil
}

func (d *download) Read(p []byte) (int, error) {
	if err := d.ctx.Err(); err != nil {
		return 0, err
	}
	if len(d.pending) == 0 {
		if len(d.remaining) == 0 {
			return 0, io.EOF
		}
		next := d.remaining[0]
		if cap(d.buf) < next.n {
			d.buf = make([]byte, next.n)
		}
		block := d.buf[:next.n]
		if _, err := io.ReadFull(d.src, block); err != nil || sha256.Sum256(block) != next.digest {
			return 0, invalid
		}
		d.pending = block
		d.remaining = d.remaining[1:]
	}
	n := copy(p, d.pending)
	d.pending = d.pending[n:]
	return n, nil
}
