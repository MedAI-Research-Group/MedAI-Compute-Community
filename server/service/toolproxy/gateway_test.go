package toolproxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/service/toolproxy"
)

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
