package instance

import (
	"context"
	"io"
	"sync"
)

// Counts are local to one pass. Docker exports the merged filesystem, so
// scanned bytes include unchanged image data and are not bytes copied.
type SwitchProgress struct {
	Stage        string `json:"stage"`
	Entries      int    `json:"entries"`
	TotalEntries int    `json:"totalEntries"`
	ScannedBytes int64  `json:"scannedBytes"`
}

type switchProgressKey struct {
	actor, instance uint
	token           string
}

type switchTracker struct {
	mu      sync.Mutex
	current SwitchProgress
}

type switchTrackerKey struct{}

// Confirmation holds provisionMu for the entire migration. Polls must never
// need that lock, and must not consume, extend or cancel a preview.
var activeSwitches sync.Map // switchProgressKey -> *switchTracker

func trackSwitch(ctx context.Context, actor, id uint, token string) (context.Context, func()) {
	key := switchProgressKey{actor, id, token}
	t := &switchTracker{current: SwitchProgress{Stage: "checking"}}
	activeSwitches.Store(key, t)
	return context.WithValue(ctx, switchTrackerKey{}, t), func() { activeSwitches.Delete(key) }
}

func ReadSwitchProgress(actor, id uint, token string) (SwitchProgress, bool) {
	v, ok := activeSwitches.Load(switchProgressKey{actor, id, token})
	if !ok {
		return SwitchProgress{}, false
	}
	t := v.(*switchTracker)
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.current, true
}

func switchStage(ctx context.Context, stage string) {
	if t, ok := ctx.Value(switchTrackerKey{}).(*switchTracker); ok {
		t.mu.Lock()
		t.current = SwitchProgress{Stage: stage}
		t.mu.Unlock()
	}
}

func (t *switchTracker) scan(src io.Reader, total int) io.Reader {
	if t == nil {
		return src
	}
	t.mu.Lock()
	t.current.TotalEntries = total
	t.mu.Unlock()
	return io.TeeReader(src, t)
}

func (t *switchTracker) Write(p []byte) (int, error) {
	t.mu.Lock()
	t.current.ScannedBytes += int64(len(p))
	t.mu.Unlock()
	return len(p), nil
}

func (t *switchTracker) processed() {
	if t != nil {
		t.mu.Lock()
		t.current.Entries++
		t.mu.Unlock()
	}
}
