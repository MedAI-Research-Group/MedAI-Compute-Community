package toolproxy

import (
	"context"
	"net/http"
	"sync/atomic"
)

// Activity tracks outstanding saves and detects writes racing the probe.
type Activity struct {
	writes     atomic.Int64
	generation atomic.Uint64
}

func (a *Activity) Track(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			a.writes.Add(1)
			a.generation.Add(1)
			defer a.writes.Add(-1)
		}
		next.ServeHTTP(w, r)
	})
}

func (a *Activity) Idle(ctx context.Context, probe func(context.Context) bool) bool {
	before := a.generation.Load()
	return a.writes.Load() == 0 && probe(ctx) && ctx.Err() == nil && before == a.generation.Load() && a.writes.Load() == 0
}
