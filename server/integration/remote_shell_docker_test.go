package integration

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/service/jumpbox"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gorilla/websocket"
)

// Called only inside the disposable, route-free Docker namespace. The target
// has a verified system disk, no datasets and an upstream member session.
func (f fileFixture) checkRemoteShells(t *testing.T, id, owner uint, name, token, peerToken string) {
	// The gateway closes the socket before persisting the disconnect
	// audit. The next SSO exchange can overlap that write. Use the same
	// SQLite pool as deploy/medai-tianqi/config.example.yaml for this
	// client test, without changing the scheduler concurrency fixtures.
	pool, err := f.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.SetMaxOpenConns(pool.Stats().MaxOpenConnections)
	pool.SetMaxOpenConns(1)
	uid := strings.TrimSpace(dockerOutput(t, "exec", name, "id", "-u"))
	if uid == "" || uid == "0" {
		t.Fatal("expected non-root Docker user")
	}
	dir := t.TempDir()
	key := func(filename string) string {
		file := filepath.Join(dir, filename)
		if err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", file).Run(); err != nil {
			t.Fatal(err)
		}
		pub, err := os.ReadFile(file + ".pub")
		if err != nil {
			t.Fatal(err)
		}
		return string(pub)
	}
	host, member := key("host"), key("member")
	config := &global.GVA_CONFIG.Jumpbox
	before := *config
	t.Cleanup(func() { *config = before })
	config.ServerIp, config.Enabled, config.Port, config.HostKey = "127.0.0.1", true, 2226, filepath.Join(dir, "host")
	if err := jumpbox.StartJumpboxServer(); err != nil {
		t.Fatal(err)
	}
	var keyRecord struct{ ID uint }

	reset := func() string {
		var data struct{ InitialSSHPassword string }
		expectFileResponse(t, f.json("POST", "/instance/resetPassword", token, map[string]uint{"id": id}), 0, &data)
		if data.InitialSSHPassword == "" {
			t.Fatal("expected generated password")
		}
		return data.InitialSSHPassword
	}
	password := reset()
	knownHosts, ask := filepath.Join(dir, "known_hosts"), filepath.Join(dir, "ask")
	if err := os.WriteFile(knownHosts, []byte("[127.0.0.1]:2226 "+host), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ask, []byte("#!/bin/sh\nprintf '%s\\n' \"$LAB_PASSWORD\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	identity := "member"
	method := "password"
	username := fmt.Sprintf("inst-%d", id)
	client := func(ctx context.Context, password string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "ssh", "-F", "/dev/null", "-o", "NumberOfPasswordPrompts=1", "-o", "PreferredAuthentications="+method,
			"-o", "StrictHostKeyChecking=yes", "-o", "UserKnownHostsFile="+knownHosts,
			"-o", "IdentitiesOnly=yes", "-i", filepath.Join(dir, identity), "-tt", "-p", "2226", username+"@127.0.0.1")
		cmd.Env = append(os.Environ(), "SSH_ASKPASS_REQUIRE=force", "SSH_ASKPASS="+ask, "LAB_PASSWORD="+password, "LC_ALL=C")
		return cmd
	}
	login := func(t *testing.T, password string, allow bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		cmd := client(ctx, password)
		cmd.Stdin = strings.NewReader("printf 'shell-%s\\n' \"$(id -u)\" | tee /data/ssh-check\nexit 0\n")
		out, err := cmd.CombinedOutput()
		if !allow {
			if err == nil || !strings.Contains(string(out), "Permission denied") {
				t.Fatalf("expected rejected OpenSSH authentication, got %v", err)
			}
			return
		}
		if err != nil || !strings.Contains(string(out), "shell-"+uid) {
			t.Fatalf("OpenSSH shell failed: %v, received expected UID: %v", err, strings.Contains(string(out), "shell-"+uid))
		}
	}
	expectFileResponse(t, f.json("POST", "/instance/sshKeys", peerToken, map[string]string{"publicKey": key("peer")}), 0, nil)
	project := func() string {
		t.Helper()
		var target jumpbox.RemoteSSHConfig
		path := fmt.Sprintf("/instance/remoteSSH?ID=%d", id)
		res := f.call("GET", path, token, "", nil, nil)
		expectFileResponse(t, res, 0, &target)
		if !target.Ready || !strings.HasPrefix(target.Username, fmt.Sprintf("inst-%d-", id)) ||
			strings.Contains(res.Body.String(), password) || strings.Contains(res.Body.String(), token) {
			t.Fatal("missing or unsafe Remote-SSH target")
		}
		return target.Username
	}
	// Fresh instances must work without registering any key.
	username = project()
	login(t, "WrongPass9", false)
	login(t, password, true)
	changeMode := func(mode string) {
		t.Helper()
		expectFileResponse(t, f.json("POST", "/instance/resetPassword", token, map[string]any{"id": id, "modeOnly": true, "sshAuthMode": mode}), 0, nil)
	}
	expectFileResponse(t, f.json("POST", "/instance/sshKeys", token, map[string]string{"publicKey": member}), 0, &keyRecord)
	changeMode("key")
	login(t, password, false)
	method = "publickey"
	username = project()
	login(t, "", true)
	identity = "peer"
	login(t, "", false)
	identity = "member"
	changeMode("both")
	login(t, "", false)
	method = "publickey,password"
	username = project()
	login(t, password, true)
	identity = "peer"
	login(t, password, false)
	identity = "member"
	for _, action := range []string{"stopInstance", "startContainer"} {
		expectFileResponse(t, f.call("POST", fmt.Sprintf("/instance/%s?ID=%d", action, id), token, "", nil, nil), 0, nil)
		login(t, password, false)
	}
	username = project()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	reconnect := client(ctx, password)
	reconnect.Stdin = strings.NewReader("cat /data/ssh-check\nexit 0\n")
	if out, err := reconnect.CombinedOutput(); err != nil || !strings.Contains(string(out), "shell-"+uid) {
		t.Fatal("new Remote-SSH target could not read the saved project")
	}
	username = fmt.Sprintf("inst-%d", id)
	login(t, password, true)
	t.Run("SFTP and SCP", func(t *testing.T) {
		f.checkTransfers(t, id, name, uid, dir, token, client(t.Context(), password).Env)
	})

	server := httptest.NewServer(f.router)
	defer server.Close()
	url := fmt.Sprintf("ws%s/api/instance/terminal?ID=%d&shell=sh", strings.TrimPrefix(server.URL, "http"), id)
	ws, _, err := websocket.DefaultDialer.Dial(url, http.Header{"X-Token": {token}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(25 * time.Second))
	if err := ws.WriteMessage(websocket.TextMessage, []byte("printf 'web-%s\\n' \"$(cat /data/ssh-check)\"\n")); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	for !strings.Contains(output.String(), "web-shell-"+uid) {
		_, message, err := ws.ReadMessage()
		if err != nil || output.Len() > 65536 {
			t.Fatalf("web terminal could not read SSH output: %v", err)
		}
		output.Write(message)
	}
	checkDisconnect := func(t *testing.T, current string, change func()) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		defer cancel()
		active := client(ctx, current)
		input, err := active.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		defer input.Close()
		stdout, err := active.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := active.Start(); err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprintln(input, "echo active-$(id -u)"); err != nil {
			t.Fatal(err)
		}
		lines := bufio.NewScanner(stdout)
		for {
			if !lines.Scan() {
				t.Fatal("OpenSSH disconnected before access change")
			}
			if strings.Contains(lines.Text(), "active-"+uid) {
				break
			}
		}
		change()
		login(t, current, false)
		for lines.Scan() {
		}
		if err := active.Wait(); err == nil || ctx.Err() != nil || lines.Err() != nil {
			t.Fatalf("active SSH connection not revoked cleanly: %v, %v", err, ctx.Err())
		}
	}
	var next string
	checkDisconnect(t, password, func() { next = reset() })
	expectTerminalClosed(t, ws)
	login(t, next, true)
	const roles = "/user/setUserAuthorities"
	if _, err := utils.GetCasbin().AddPolicy("888", roles, "POST"); err != nil {
		t.Fatal(err)
	}
	assign := func(t *testing.T, role uint) {
		t.Helper()
		expectFileResponse(t, f.json("POST", roles, f.admin, map[string]any{"ID": owner, "authorityIds": []uint{role}}), 0, nil)
	}
	for _, scenario := range []string{"disabled", "readonly"} {
		if !t.Run(scenario, func(t *testing.T) {
			if scenario == "readonly" {
				terminal, _, err := websocket.DefaultDialer.Dial(url, http.Header{"X-Token": {token}})
				if err != nil {
					t.Fatal(err)
				}
				defer terminal.Close()
				checkDisconnect(t, next, func() { assign(t, 9001) })
				expectTerminalClosed(t, terminal)
				login(t, next, false)
				assign(t, 9002)
				return
			}
			status := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
			}))
			defer status.Close()
			checkDisconnect(t, next, func() {
				t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", status.URL+"/verify")
			})
		}) {
			t.FailNow()
		}
		login(t, next, false)
		_, token = f.memberLogin(t)(2)
		login(t, next, false) // A fresh web session cannot reauthorize the old SSH key.
		identity = "after-" + scenario
		expectFileResponse(t, f.json("POST", "/instance/sshKeys", token, map[string]string{"publicKey": key(identity)}), 0, &keyRecord)
	}
	checkDisconnect(t, next, func() {
		expectFileResponse(t, f.json("DELETE", "/instance/sshKeys", token, map[string]uint{"id": keyRecord.ID}), 0, nil)
	})
	f.checkRemoteAudit(t, id, password, next, token, peerToken, "web-shell-"+uid, "synthetic-private-contents")
	if strings.TrimSpace(dockerOutput(t, "inspect", "--format", "{{.State.Status}}", name)) != "running" {
		t.Fatal("remote disconnect stopped the instance")
	}
}

func expectTerminalClosed(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	ws.SetReadDeadline(time.Now().Add(20 * time.Second))
	for {
		if _, _, err := ws.ReadMessage(); err != nil {
			if !websocket.IsCloseError(err, websocket.CloseAbnormalClosure, websocket.CloseNormalClosure) {
				t.Fatalf("terminal not closed after access change: %v", err)
			}
			return
		}
	}
}

func (f fileFixture) checkRemoteAudit(t *testing.T, id uint, secrets ...string) {
	t.Helper()
	for _, action := range []string{"instance.stop", "instance.start", "instance.restart", "credential.reset", "terminal.connect", "ssh.login", "ssh.disconnect"} {
		var page struct {
			List []struct {
				ActorID, OwnerID, InstanceID         uint
				ActorKind, Result, Reason, RequestID string
			}
		}
		path := fmt.Sprintf("/hostSystem/audit?instanceId=%d&action=%s", id, action)
		res := f.call("GET", path, f.admin, "", nil, nil)
		expectFileResponse(t, res, 0, &page)
		for _, secret := range secrets {
			if strings.Contains(res.Body.String(), secret) {
				t.Fatalf("%s audit leaked sensitive data", action)
			}
		}
		var own, peerDenied, stopped bool
		for _, e := range page.List {
			if e.InstanceID != id || e.OwnerID == 0 || e.RequestID == "" {
				t.Fatalf("missing %s audit attribution", action)
			}
			if e.ActorKind != "member" || e.ActorID == 0 {
				continue
			}
			if e.ActorID != e.OwnerID {
				peerDenied = peerDenied || e.Result == "denied" && e.Reason == "invalid_credentials_or_access"
				continue
			}
			stopped = stopped || e.Result == "denied" && e.Reason == "instance_unavailable"
			if action == "ssh.disconnect" {
				own = own || e.Result == "denied" && e.Reason == "access_changed"
			} else {
				own = own || e.Result == "success"
			}
		}
		if !own || action == "ssh.login" && (!peerDenied || !stopped) {
			t.Fatalf("incomplete %s audit: own=%t peerDenied=%t stopped=%t", action, own, peerDenied, stopped)
		}
	}
}
