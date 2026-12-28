package filemanager

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

type publicationKey struct {
	kind string
	id   uint
}

type publicationContextKey struct{}

// The review is durable. These counters cover only the current copy attempt.
var publications sync.Map // publicationKey -> *publicationMeter

type publicationMeter struct {
	mu          sync.Mutex
	stage       string
	copied      int64
	sampleBytes int64
	sampleTime  time.Time
	speed       int64
}

func TrackPublication(ctx context.Context, kind string, id uint) (context.Context, func()) {
	key := publicationKey{kind, id}
	m := &publicationMeter{stage: "checking"}
	publications.Store(key, m)
	return context.WithValue(ctx, publicationContextKey{}, m), func() { publications.CompareAndDelete(key, m) }
}

func SetPublicationStage(ctx context.Context, stage string) {
	if m, ok := ctx.Value(publicationContextKey{}).(*publicationMeter); ok {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.stage = stage
		if stage == "copying" {
			m.sampleTime = time.Now()
		}
	}
}

func PublicationStatus(kind string, id uint) (stage string, copied, bytesPerSecond int64) {
	value, ok := publications.Load(publicationKey{kind, id})
	if !ok {
		return "queued", 0, 0
	}
	m := value.(*publicationMeter)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stage == "copying" && time.Since(m.sampleTime) < 5*time.Second {
		bytesPerSecond = m.speed
	}
	return m.stage, m.copied, bytesPerSecond
}

func (m *publicationMeter) record(n int, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.copied += int64(n)
	if elapsed := now.Sub(m.sampleTime); elapsed >= time.Second {
		m.speed = int64(float64(m.copied-m.sampleBytes) / elapsed.Seconds())
		m.sampleTime, m.sampleBytes = now, m.copied
	}
}

type publicationProgressKey struct{}

// WithPublicationProgress accounts only for bytes still to be written.
// The filesystem quota already charges completed writes.
func WithPublicationProgress(ctx context.Context, remaining *atomic.Int64) context.Context {
	return context.WithValue(ctx, publicationProgressKey{}, remaining)
}

type publicationWriter struct {
	dst       io.Writer
	remaining *atomic.Int64
	meter     *publicationMeter
}

func PublicationWriter(ctx context.Context, dst io.Writer) io.Writer {
	remaining, _ := ctx.Value(publicationProgressKey{}).(*atomic.Int64)
	meter, _ := ctx.Value(publicationContextKey{}).(*publicationMeter)
	if remaining == nil && meter == nil {
		return dst
	}
	return publicationWriter{dst, remaining, meter}
}

func (w publicationWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	if w.remaining != nil {
		w.remaining.Add(-int64(n))
	}
	if w.meter != nil {
		w.meter.record(n, time.Now())
	}
	return n, err
}
