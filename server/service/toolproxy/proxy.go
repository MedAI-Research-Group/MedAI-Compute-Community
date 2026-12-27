package toolproxy

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"time"
)

// Proxy pins all HTTP and upgraded requests to one instance-local socket.
// dial must never accept a destination supplied by the browser.
func Proxy(port int, dial func(context.Context, string, string) (net.Conn, error)) http.Handler {
	target := &url.URL{Scheme: "http", Host: "127.0.0.1:" + strconv.Itoa(port)}
	return &httputil.ReverseProxy{
		Transport: &http.Transport{DialContext: dial, DisableKeepAlives: true, ResponseHeaderTimeout: 60 * time.Second},
		ErrorLog:  log.New(io.Discard, "", 0),
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			p.Out.Host = target.Host
			if p.In.Header.Get("Origin") != "" {
				p.Out.Header.Set("Origin", target.String())
			}
		},
		ModifyResponse: func(r *http.Response) error {
			xsrf := r.Cookies()
			for _, k := range []string{"Set-Cookie", "Cache-Control", "Referrer-Policy", "Clear-Site-Data", "Alt-Svc", "Service-Worker-Allowed", "X-Accel-Redirect"} {
				r.Header.Del(k)
			}
			for _, c := range xsrf {
				if c.Name == "_xsrf" {
					c.Domain = ""
					c.Path = "/"
					c.Secure = r.Request.Context().Value(plainHTTPKey{}) != true
					c.SameSite = http.SameSiteStrictMode
					r.Header.Add("Set-Cookie", c.String())
				}
			}
			if u, err := r.Location(); err == nil && u.Host == target.Host {
				r.Header.Set("Location", u.RequestURI())
			}
			return nil
		},
	}
}
