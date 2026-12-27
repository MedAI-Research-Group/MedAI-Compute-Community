package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

func (f fileFixture) testContainerAccess(t *testing.T) {
	pulse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Sub string }
		json.NewDecoder(r.Body).Decode(&request)
		fmt.Fprintf(w, `{"sub":%q,"compute_role":"member","session_version":1}`, request.Sub)
	}))
	defer pulse.Close()
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", pulse.URL+"/verify")
	t.Setenv("MEDAI_PULSE_SSO_SECRET", strings.Repeat("x", 32))
	member := func(name string) (uint, string) {
		u := system.SysUser{Username: name, UUID: uuid.New(), AuthorityId: 9002, ExternalSub: &name, ComputeRole: "member", SessionVersion: 1}
		if err := f.db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		token, _, err := utils.LoginToken(&u)
		if err != nil {
			t.Fatal(err)
		}
		return u.ID, token
	}
	owner, alice := member("alice")
	_, bob := member("bob")
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/_ping":
			w.Header().Set("API-Version", "1.45")
		case strings.HasSuffix(r.URL.Path, "/containers/target/json"):
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"Id":"target","Config":{"Tty":true},"State":{"Running":true,"Status":"running"}}`)
		case strings.HasSuffix(r.URL.Path, "/containers/target/logs"):
			fmt.Fprint(w, "private-output")
		case strings.HasSuffix(r.URL.Path, "/containers/target/exec"):
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"Id":"session"}`)
		case strings.HasSuffix(r.URL.Path, "/exec/session/start"):
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			fmt.Fprint(conn, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\nterminal-output")
			buffer := make([]byte, 256)
			for {
				if _, err := conn.Read(buffer); err != nil {
					return
				}
			}
		default:
			t.Errorf("unexpected Docker command %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer daemon.Close()
	node := computenode.ComputeNode{UseTls: ptr(false), DockerAddress: ptr(strings.Replace(daemon.URL, "http://", "tcp://", 1))}
	if err := f.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	target := instance.Instance{NodeId: ptr(int64(node.ID)), UserId: ptr(int64(owner)), ContainerId: ptr("target"), ContainerStatus: ptr("running")}
	if err := f.db.Create(&target).Error; err != nil {
		t.Fatal(err)
	}
	logs := fmt.Sprintf("/instance/getContainerLogs?ID=%d", target.ID)
	res := f.call("GET", logs, alice, "", nil, nil)
	var output string
	expectFileResponse(t, res, 0, &output)
	if output != "private-output" || res.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(res.Body.String())
	}
	expectFileResponse(t, f.call("GET", logs+"&tail=all", alice, "", nil, nil), 7, nil)
	expectFileResponse(t, f.call("GET", logs, bob, "", nil, nil), 7, nil)
	terminal := fmt.Sprintf("/instance/terminal?ID=%d", target.ID)
	if msg := expectFileResponse(t, f.call("GET", terminal, bob, "", nil, nil), 7, nil); msg != "没有权限" {
		t.Fatal(msg)
	}
	if msg := expectFileResponse(t, f.call("GET", terminal, alice, "", nil, nil), 7, nil); !strings.Contains(msg, "系统盘") {
		t.Fatal(msg)
	}
	if err := f.db.Model(&system.SysUser{}).Where("id = ?", owner).Update("enable", 2).Error; err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{logs, terminal} {
		if res := f.call("GET", endpoint, alice, "", nil, nil); res.Code != 401 {
			t.Fatal(res.Body.String())
		}
	}
	// Legacy administrator nodes support a simulated Docker stream without privileged host access.
	t.Setenv("MEDAI_NETWORK_SOCKET", "")
	if err := os.Unsetenv("MEDAI_NETWORK_SOCKET"); err != nil {
		t.Fatal(err)
	}
	adminID, admin := f.tokenFor(t, 888)
	if _, err := utils.GetCasbin().AddPolicy("888", "/instance/terminal", "GET"); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&target).Update("user_id", adminID).Error; err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(f.router)
	defer server.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api"+terminal, http.Header{"X-Token": {admin}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(20 * time.Second))
	if _, out, err := ws.ReadMessage(); err != nil || string(out) != "terminal-output" {
		t.Fatalf("unexpected stream %s %v", out, err)
	}
	if err := ws.WriteMessage(websocket.TextMessage, []byte("terminal-secret")); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&system.SysUser{}).Where("id = ?", adminID).Update("enable", 2).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseAbnormalClosure, websocket.CloseNormalClosure) {
		t.Fatalf("expected revocation, got %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		audit := f.call("GET", fmt.Sprintf("/hostSystem/audit?instanceId=%d", target.ID), f.admin, "", nil, nil)
		body := audit.Body.String()
		if strings.Contains(body, "terminal-secret") || strings.Contains(body, "terminal-output") || strings.Contains(body, "private-output") {
			t.Fatal("audit contained private output")
		}
		var events struct{ List []system.ComputeEvent }
		expectFileResponse(t, audit, 0, &events)
		var connected, disconnected string
		for _, event := range events.List {
			if event.ActorID != adminID || event.OwnerID != adminID || event.Result != "success" {
				continue
			}
			if event.Action == "terminal.connect" {
				connected = event.RequestID
			}
			if event.Action == "terminal.disconnect" && event.Reason == "session_revoked" {
				disconnected = event.RequestID
			}
		}
		if connected != "" && connected == disconnected {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(body)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
