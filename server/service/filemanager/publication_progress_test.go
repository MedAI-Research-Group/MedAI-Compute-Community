package filemanager

import (
	"io"
	"sync/atomic"
	"testing"
	"time"
)

func TestPublicationMeter(t *testing.T) {
	ctx, finish := TrackPublication(t.Context(), "model", 42)
	defer finish()
	var remaining atomic.Int64
	remaining.Store(100)
	ctx = WithPublicationProgress(ctx, &remaining)
	SetPublicationStage(ctx, "copying")
	meter := ctx.Value(publicationContextKey{}).(*publicationMeter)
	meter.sampleTime = time.Now().Add(-2 * time.Second)
	if _, err := PublicationWriter(ctx, io.Discard).Write(make([]byte, 80)); err != nil {
		t.Fatal(err)
	}
	stage, copied, rate := PublicationStatus("model", 42)
	if stage != "copying" || copied != 80 || rate < 1 || rate > 40 || remaining.Load() != 20 {
		t.Fatal(stage, copied, rate, remaining.Load())
	}
	SetPublicationStage(ctx, "verifying")
	if stage, copied, rate = PublicationStatus("model", 42); stage != "verifying" || copied != 80 || rate != 0 {
		t.Fatal(stage, copied, rate)
	}
	finish()
	if stage, copied, rate = PublicationStatus("model", 42); stage != "queued" || copied != 0 || rate != 0 {
		t.Fatal("stale meter after retry", stage, copied, rate)
	}
}
