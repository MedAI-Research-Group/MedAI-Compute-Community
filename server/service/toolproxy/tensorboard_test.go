package toolproxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/service/toolproxy"
)

func TestTensorBoardSwitch(t *testing.T) {
	var pool toolproxy.Pool
	ctx := context.Background()
	a := toolproxy.Target{Kind: "tensorboard", Instance: 7, Owner: 1, Workspace: 2, Boot: "first", Directory: "/data/p", Run: "a"}
	launch := func(context.Context) (*toolproxy.Service, error) {
		done := make(chan struct{})
		return &toolproxy.Service{Done: done, Ready: func(context.Context) bool { return true }, Stop: func(context.Context) error { close(done); return nil }}, nil
	}
	first, err := pool.Open(ctx, a, launch)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := pool.Open(ctx, a, launch); err != nil || s != first {
		t.Fatal("reconnect did not reuse service")
	}
	other := a
	other.Owner++
	if _, err := pool.Open(ctx, other, launch); err == nil {
		t.Fatal("cross-account switch")
	}
	b := a
	b.Run = "b"
	second, err := pool.Open(ctx, b, launch)
	if err != nil || second == first {
		t.Fatal("batch switch reused service", err)
	}
	select {
	case <-first.Done:
	default:
		t.Fatal("old grant remains live")
	}
	if pool.Stop(ctx, a) == nil {
		t.Fatal("stale stop")
	}
	b.Directory = "/data/p/events"
	if s, err := pool.Open(ctx, b, launch); err != nil || s == second {
		t.Fatal("directory switch reused service", err)
	}
	// Stopping from a reopened archive still works after the directory
	// was renamed or removed. The run and container generation must match.
	b.Directory = "/data"
	b.Inode = 0
	if pool.Stop(ctx, b) != nil {
		t.Fatal("stop failed")
	}
}

func TestTensorBoardGrantIsolation(t *testing.T) {
	gateway := toolproxy.New("tools.test", "https://compute.example")
	var generation atomic.Int32
	generation.Store(1)
	issue := func(loss string) toolproxy.Link {
		boot := generation.Load()
		link := gateway.Issue(func(context.Context) bool { return generation.Load() == boot },
			http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(loss)) }))
		t.Cleanup(link.Revoke)
		return link
	}
	enter := func(link toolproxy.Link) *http.Cookie {
		req := httptest.NewRequest("POST", link.Origin+"/_enter", strings.NewReader("ticket="+link.Ticket))
		req.Header.Set("Origin", "https://compute.example")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		gateway.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		return w.Result().Cookies()[0]
	}
	read := func(link toolproxy.Link, cookie *http.Cookie, code int, loss string) {
		t.Helper()
		r := httptest.NewRequest("GET", link.Origin+"/data/plugin/scalars/scalars?run=.&tag=loss", nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		gateway.ServeHTTP(w, r)
		if w.Code != code || code == 200 && w.Body.String() != loss {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	a := issue("0.25")
	first := enter(a)
	read(a, first, 200, "0.25")
	read(a, first, 200, "0.25")
	generation.Add(1)
	read(a, first, 403, "")
	b := issue("0.75")
	second := enter(b)
	read(b, first, 403, "")
	read(b, second, 200, "0.75")
	b.Revoke()
	read(b, second, 403, "")
}
