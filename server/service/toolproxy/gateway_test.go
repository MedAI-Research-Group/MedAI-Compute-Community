package toolproxy_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/service/toolproxy"
)

func TestHTTPToolSession(t *testing.T) {
	const console = "http://192.0.2.5"
	var revoked atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "_xsrf=only" || r.Header.Get("X-Token") != "" || r.Header.Get("Authorization") != "" {
			t.Error("platform credentials leaked")
		}
		http.SetCookie(w, &http.Cookie{Name: "_xsrf", Value: "next", Domain: "tools.test"})
		http.SetCookie(w, &http.Cookie{Name: "other", Value: "drop"})
		w.WriteHeader(204)
	}))
	defer upstream.Close()
	g := toolproxy.NewHTTP("tools.test", console)
	link := g.Issue(func(context.Context) bool { return !revoked.Load() }, toolproxy.Proxy(8888, func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", upstream.Listener.Addr().String())
	}))
	defer link.Revoke()
	if !strings.HasPrefix(link.Origin, "http://") {
		t.Fatal("wrong HTTP tool origin")
	}
	visit := func(path, origin string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", link.Origin+path, strings.NewReader("ticket="+link.Ticket))
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Token", "private")
		req.Header.Set("Authorization", "private")
		req.AddCookie(&http.Cookie{Name: "_xsrf", Value: "only"})
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		g.ServeHTTP(w, req)
		return w
	}
	if visit("/_enter", "http://other.test", nil).Code != 403 {
		t.Fatal("foreign console")
	}
	cookies := visit("/_enter", console, nil).Result().Cookies()
	if len(cookies) != 1 || cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Domain != "" {
		t.Fatal("bad HTTP session")
	}
	c := cookies[0]
	if visit("/_enter", console, nil).Code != 403 || visit("/api", link.Origin, nil).Code != 403 ||
		visit("/api", console, c).Code != 403 || visit("/api", "null", c).Code != 403 {
		t.Fatal("invalid request accepted")
	}
	res := visit("/api", link.Origin, c).Result()
	xsrf := res.Cookies()
	if res.StatusCode != 204 || len(xsrf) != 1 || xsrf[0].Name != "_xsrf" || xsrf[0].Secure || xsrf[0].Domain != "" {
		t.Fatal("XSRF cookie not scoped to HTTP tool")
	}
	revoked.Store(true)
	if visit("/api", link.Origin, c).Code != 403 {
		t.Fatal("revoked session accepted")
	}
}

func TestBrowserGrant(t *testing.T) {
	g := toolproxy.New("tools.test", "https://compute.example")
	link := g.Issue(func(context.Context) bool { return true }, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("credentials forwarded")
		}
		w.WriteHeader(204)
	}))
	visit := func(ticket string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", link.Origin+"/lab", nil)
		if ticket != "" {
			r = httptest.NewRequest("POST", link.Origin+"/_enter", strings.NewReader("ticket="+ticket))
			r.Header.Set("Origin", "https://compute.example")
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		r.Header.Set("Authorization", "secret")
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		return w
	}
	if visit("", nil).Code != 403 {
		t.Fatal("copied URL accepted")
	}
	cookies := visit(link.Ticket, nil).Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || visit("", cookies[0]).Code != 204 {
		t.Fatal("entry failed")
	}
	if visit(link.Ticket, nil).Code != 403 {
		t.Fatal("replayed ticket")
	}
	link.Revoke()
	if visit("", cookies[0]).Code != 403 {
		t.Fatal("old session accepted")
	}
}

func TestOpenPageDoesNotProtectIdleInstanceButSaveDoes(t *testing.T) {
	var activity toolproxy.Activity
	probe := func(context.Context) bool { return true }
	ctx := context.Background()
	for _, method := range []string{"GET", "PUT"} {
		h := activity.Track(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if activity.Idle(ctx, probe) != (method == "GET") {
				t.Errorf("incorrect idle status for %s", method)
			}
		}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, "/api/contents/project.ipynb", nil))
	}
	if activity.Idle(ctx, func(context.Context) bool { return false }) {
		t.Fatal("unknown kernel state treated as idle")
	}
}

func TestToolOriginCannotPersistWorker(t *testing.T) {
	g := toolproxy.New("tools.test", "https://compute.example")
	link := g.Issue(func(context.Context) bool { return true }, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer link.Revoke()
	enter := httptest.NewRequest("POST", link.Origin+"/_enter", strings.NewReader("ticket="+link.Ticket))
	enter.Header.Set("Origin", "https://compute.example")
	enter.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, enter)
	req := httptest.NewRequest("GET", link.Origin+"/worker.js", nil)
	req.AddCookie(w.Result().Cookies()[0])
	req.Header.Set("Service-Worker", "script")
	w = httptest.NewRecorder()
	g.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal("worker could keep serving a revoked origin")
	}
}
