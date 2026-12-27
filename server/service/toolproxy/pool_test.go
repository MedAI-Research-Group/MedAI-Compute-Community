package toolproxy_test

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/service/toolproxy"
)

func TestConcurrentOpenAndStop(t *testing.T) {
	var pool toolproxy.Pool
	var starts, stops atomic.Int32
	target := toolproxy.Target{Instance: 7, Owner: 1, Kind: "lab", Directory: "/data/project", Boot: "first"}
	launch := func(context.Context) (*toolproxy.Service, error) {
		starts.Add(1)
		return &toolproxy.Service{Handler: http.NotFoundHandler(), Ready: func(context.Context) bool { return true }, Stop: func(context.Context) error { stops.Add(1); return nil }}, nil
	}
	ctx := context.Background()
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := pool.Open(ctx, target, launch); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if starts.Load() != 1 {
		t.Fatal("duplicate launch")
	}
	other := target
	other.Owner = 2
	if pool.Stop(ctx, other) == nil || stops.Load() != 0 {
		t.Fatal("cross-account stop")
	}
	other = target
	other.Directory = "/data/another"
	if _, err := pool.Open(ctx, other, launch); err == nil {
		t.Fatal("reused another root")
	}
	if pool.Stop(ctx, target) != nil || stops.Load() != 1 {
		t.Fatal("stop failed")
	}
	if _, err := pool.Open(ctx, target, launch); err != nil || starts.Load() != 2 {
		t.Fatal("retry failed")
	}
}
