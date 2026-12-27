package toolproxy_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/service/toolproxy"
	"github.com/gorilla/websocket"
)

func TestKernelChannelRevoked(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1:8888" || r.Header.Get("Origin") != "http://127.0.0.1:8888" {
			t.Error("unexpected host or origin")
		}
		u := websocket.Upgrader{}
		conn, err := u.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		conn.WriteMessage(websocket.TextMessage, []byte("ready"))
		conn.ReadMessage()
	}))
	defer upstream.Close()
	proxy := toolproxy.Proxy(8888, func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", upstream.Listener.Addr().String())
	})
	g := toolproxy.New("tools.test", "https://compute.example")
	link := g.Issue(func(context.Context) bool { return true }, proxy)
	server := httptest.NewServer(g)
	defer server.Close()
	r := httptest.NewRequest("POST", link.Origin+"/_enter", strings.NewReader("ticket="+link.Ticket))
	r.Header.Set("Origin", "https://compute.example")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	h := http.Header{"Host": {r.Host}, "Cookie": {w.Result().Cookies()[0].String()}, "Origin": {"https://other.tools.test"}}
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/kernels/1/channels"
	if _, resp, err := websocket.DefaultDialer.Dial(url, h); err == nil || resp.StatusCode != 403 {
		t.Fatal("foreign origin")
	}
	h.Set("Origin", link.Origin)
	ws, _, err := websocket.DefaultDialer.Dial(url, h)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, msg, err := ws.ReadMessage(); err != nil || string(msg) != "ready" {
		t.Fatal(err)
	}
	link.Revoke()
	if _, _, err := ws.ReadMessage(); err == nil || !websocket.IsCloseError(err, websocket.CloseAbnormalClosure) {
		t.Fatalf("channel still open: %v", err)
	}
}
