// Package toolproxy serves instance-controlled applications on disposable
// origins. It must be mounted on its own listener, never under the Compute UI.
package toolproxy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

type plainHTTPKey struct{}

type Gateway struct {
	domain, console    string
	scheme, cookieName string
	grants             sync.Map
}

func New(domain, console string) *Gateway {
	return &Gateway{domain: domain, console: console, scheme: "https", cookieName: "__Host-medai-tool"}
}

// NewHTTP is for explicitly configured, separate plain HTTP sites only.
func NewHTTP(domain, console string) *Gateway {
	return &Gateway{domain: domain, console: console, scheme: "http", cookieName: "medai-tool-http"}
}

type Link struct {
	Origin string `json:"origin"`
	Ticket string `json:"ticket"`
	Revoke func() `json:"-"`
}

type grant struct {
	ctx            context.Context
	valid          func(context.Context) bool
	handler        http.Handler
	mu             sync.Mutex
	ticket, cookie string
	deadline       time.Time
	active         atomic.Int64
}

func secret() string {
	var b [24]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (g *Gateway) Issue(valid func(context.Context) bool, handler http.Handler) Link {
	return g.IssueUntil(valid, handler, nil)
}

func (g *Gateway) IssueUntil(valid func(context.Context) bool, handler http.Handler, done <-chan struct{}) Link {
	host := secret() + "." + g.domain
	ctx, cancel := context.WithCancel(context.Background())
	a := &grant{ctx: ctx, valid: valid, handler: handler, ticket: secret(), deadline: time.Now().Add(time.Minute)}
	link := Link{Origin: g.scheme + "://" + host, Ticket: a.ticket, Revoke: func() { g.grants.Delete(host); cancel() }}
	g.grants.Store(host, a)
	go func() {
		defer link.Revoke()
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case now := <-tick.C:
				a.mu.Lock()
				expired := now.After(a.deadline)
				a.mu.Unlock()
				if expired || a.active.Load() > 0 && !a.check(ctx) {
					return
				}
			}
		}
	}()
	return link
}

func (a *grant) check(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return a.ctx.Err() == nil && a.valid(ctx) && ctx.Err() == nil
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	deny := func() { http.Error(w, "请从实例页重新连接", 403) }
	raw, ok := g.grants.Load(r.Host)
	if !ok {
		deny()
		return
	}
	a := raw.(*grant)
	origin := r.Header.Get("Origin")
	if r.URL.Path == "/_enter" {
		if r.Method != "POST" || origin != g.console {
			deny()
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		ticket := r.PostFormValue("ticket")
		a.mu.Lock()
		defer a.mu.Unlock()
		if ticket == "" || ticket != a.ticket || time.Now().After(a.deadline) || !a.check(r.Context()) {
			deny()
			return
		}
		a.ticket = ""
		a.cookie = secret()
		a.deadline = time.Now().Add(8 * time.Hour)
		http.SetCookie(w, &http.Cookie{Name: g.cookieName, Value: a.cookie, Path: "/", Secure: g.scheme == "https", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		// Complete a top-level navigation before sending the Strict cookie.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<!doctype html><meta http-equiv="refresh" content="0;url=/"><a href="/">打开工具</a>`))
		return
	}
	cookie, err := r.Cookie(g.cookieName)
	a.mu.Lock()
	allowed := err == nil && a.cookie != "" && cookie.Value == a.cookie && time.Now().Before(a.deadline)
	a.mu.Unlock()
	requireOrigin := origin != "" || r.Header.Get("Upgrade") != "" || r.Method != "GET" && r.Method != "HEAD"
	if !allowed || requireOrigin && origin != g.scheme+"://"+r.Host || r.Header.Get("Sec-Fetch-Site") == "same-site" ||
		r.Header.Get("Service-Worker") != "" || r.Header.Get("Sec-Fetch-Dest") == "serviceworker" || !a.check(r.Context()) {
		deny()
		return
	}
	a.active.Add(1)
	defer a.active.Add(-1)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(a.ctx, cancel)
	defer stop()
	if g.scheme == "http" {
		ctx = context.WithValue(ctx, plainHTTPKey{}, true)
	}
	r = r.Clone(ctx)
	xsrf, _ := r.Cookie("_xsrf")
	for _, key := range []string{"Cookie", "Authorization", "X-Token", "Proxy-Authorization", "Referer"} {
		r.Header.Del(key)
	}
	if xsrf != nil {
		r.AddCookie(xsrf)
	}
	a.handler.ServeHTTP(w, r)
}
