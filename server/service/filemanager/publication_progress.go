package filemanager

import (
	"context"
	"io"
	"sync/atomic"
)

type publicationProgressKey struct{}

// WithPublicationProgress accounts only for bytes still to be written.
// The filesystem quota already charges completed writes.
func WithPublicationProgress(ctx context.Context, remaining *atomic.Int64) context.Context {
	return context.WithValue(ctx, publicationProgressKey{}, remaining)
}

type publicationWriter struct {
	dst       io.Writer
	remaining *atomic.Int64
}

func PublicationWriter(ctx context.Context, dst io.Writer) io.Writer {
	remaining, _ := ctx.Value(publicationProgressKey{}).(*atomic.Int64)
	if remaining == nil {
		return dst
	}
	return publicationWriter{dst, remaining}
}

func (w publicationWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	w.remaining.Add(-int64(n))
	return n, err
}
