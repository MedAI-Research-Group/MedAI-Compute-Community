package integration

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	instanceService "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/networkpolicy"
	"github.com/moby/moby/client"
)

func (f fileFixture) testNetworkPolicy(t *testing.T) {
	const path = "/hostSystem/networkPolicy"
	t.Setenv("MEDAI_NETWORK_SOCKET", "")
	_, member := f.tokenFor(t, system.MedAIReadOnlyAuthority)
	for _, method := range []string{"GET", "POST", "DELETE"} {
		expectFileResponse(t, f.call(method, path, member, "", nil, nil), 7, nil)
	}
	var state struct {
		Ready  bool
		Reason string
	}
	expectFileResponse(t, f.call("GET", path, f.admin, "", nil, nil), 0, &state)
	if state.Ready || state.Reason == "" {
		t.Fatal("unconfigured guard should block admission and explain why")
	}
	dir := t.TempDir()
	socket := filepath.Join(dir, "guard.sock")
	t.Setenv("MEDAI_NETWORK_SOCKET", socket)
	nft := filepath.Join(dir, "nft")
	if err := os.WriteFile(nft, []byte(`#!/bin/sh
set -eu
cd "$(dirname "$0")"
if [ "$1" = "-f" ]; then
  test ! -f fail
  cat > active
else
  cat active
fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	start := func() *http.Server {
		guard, err := networkpolicy.Open(dir, nft, "192.0.2.53", "192.0.2.80")
		if err != nil {
			t.Fatal(err)
		}
		ln, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: guard}
		go srv.Serve(ln)
		t.Cleanup(func() { srv.Close() })
		return srv
	}
	srv := start()
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/networks/medai-isolated"):
			w.Write([]byte(`{"Name":"medai-isolated","Id":"fixture","Driver":"bridge","IPAM":{"Config":[{"Subnet":"172.30.17.0/24"}]},"Options":{"com.docker.network.bridge.name":"br-medai17","com.docker.network.bridge.enable_icc":"false"}}`))
		case strings.HasSuffix(r.URL.Path, "/containers/created/json"), strings.HasSuffix(r.URL.Path, "/containers/socket/json"):
			mounts := "[]"
			if strings.HasSuffix(r.URL.Path, "/containers/socket/json") {
				mounts = `[{"Type":"bind","Source":"/var/run/docker.sock","Destination":"/run/control"}]`
			}
			w.Write([]byte(`{"State":{"Status":"created"},"HostConfig":{"NetworkMode":"medai-isolated","Dns":["192.0.2.53"],"SecurityOpt":["no-new-privileges=true"],"CapDrop":["ALL"],"RestartPolicy":{"Name":"no"}},"NetworkSettings":{"Networks":{"medai-isolated":{}}},"Mounts":` + mounts + `}`))
		case strings.HasSuffix(r.URL.Path, "/containers/legacy/json"):
			w.Write([]byte(`{"Id":"legacy","HostConfig":{"NetworkMode":"bridge"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer daemon.Close()
	remote := "tcp://" + daemon.Listener.Addr().String()
	node := &computenode.ComputeNode{DockerAddress: &remote}
	docker := new(instanceService.DockerService)
	for _, action := range []func(context.Context, *computenode.ComputeNode, string) error{docker.StartContainer, docker.RestartContainer} {
		if err := action(t.Context(), node, "legacy"); err == nil || !strings.Contains(err.Error(), "本机 Docker") {
			t.Fatalf("remote start bypassed guard: %v", err)
		}
	}
	cli, err := engine.New(client.WithHost("unix:///var/run/docker.sock"), client.WithAPIVersion("1.45"), client.WithDialContext(func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", daemon.Listener.Addr().String())
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	check := func(id string) error {
		_, err := instanceService.CheckNetworkIsolation(t.Context(), cli, id)
		return err
	}
	if err := check(""); err != nil {
		t.Fatal(err)
	}
	if err := check("created"); err != nil {
		t.Fatal(err)
	}
	if check("socket") == nil {
		t.Fatal("Docker socket exposed")
	}
	if check("legacy") == nil {
		t.Fatal("legacy network admitted for restart")
	}
	read := func() networkpolicy.Status {
		var result networkpolicy.Status
		expectFileResponse(t, f.call("GET", path, f.admin, "", nil, nil), 0, &result)
		return result
	}
	target := map[string]any{"ip": "10.20.0.5", "port": 8443}
	change := func(method, actor, action, result string, code int) {
		t.Helper()
		r := f.json(method, path, actor, target)
		expectFileResponse(t, r, code, nil)
		var page struct {
			List []struct{ Action, Result, Target string }
		}
		res := f.call("GET", "/hostSystem/audit?requestId="+r.Header().Get("X-Request-ID"), f.admin, "", nil, nil)
		expectFileResponse(t, res, 0, &page)
		if len(page.List) != 1 || page.List[0].Action != action || page.List[0].Result != result || !strings.HasPrefix(page.List[0].Target, "network/") || strings.Contains(res.Body.String(), "10.20.0.5") {
			t.Fatal(res.Body.String())
		}
	}
	change("POST", member, "network.allow", "denied", 7)
	change("POST", f.admin, "network.allow", "success", 0)
	srv.Close()
	start()
	result := read()
	if !result.Ready || len(result.Exceptions) != 1 || len(result.Audit) != 1 || result.Audit[0].Actor == 0 || result.Audit[0].At.IsZero() || result.Audit[0].Target.IP != "10.20.0.5" || !result.Audit[0].Success {
		t.Fatalf("lost policy or attribution after restart: %+v", result)
	}
	rules := func() string {
		b, err := os.ReadFile(filepath.Join(dir, "active"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, want := range []string{"10.20.0.5 tcp dport 8443 accept", "192.0.2.53 udp dport 53 accept", "192.0.2.80 tcp dport 443 accept", `ibrname "br-medai17" drop`, `iifname "br-medai17" drop`} {
		if !strings.Contains(rules(), want) {
			t.Fatal(rules())
		}
	}
	change("DELETE", f.admin, "network.revoke", "success", 0)
	if strings.Contains(rules(), "10.20.0.5") || len(read().Exceptions) != 0 {
		t.Fatal("revoked research service still allowed")
	}
	for _, ip := range []string{"127.0.0.1", "172.30.17.12", "10.0.0.0/8", "::1"} {
		expectFileResponse(t, f.json("POST", path, f.admin, map[string]any{"ip": ip, "port": 443}), 7, nil)
	}
	if err := os.WriteFile(filepath.Join(dir, "fail"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	change("POST", f.admin, "network.allow", "failure", 7)
	result = read()
	if result.Ready || len(result.Exceptions) != 0 || result.Audit[len(result.Audit)-1].Success {
		t.Fatal("failed rule appeared active")
	}
	if err := os.Remove(filepath.Join(dir, "fail")); err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.json("POST", path, f.admin, target), 0, nil)
	if !read().Ready {
		t.Fatal("healthy reapply should restore admission")
	}
	if err := os.WriteFile(filepath.Join(dir, "active"), []byte("drift"), 0600); err != nil {
		t.Fatal(err)
	}
	if read().Ready || check("") == nil {
		t.Fatal("drift should block admission")
	}
	t.Setenv("MEDAI_NETWORK_SOCKET", "")
	if check("") == nil {
		t.Fatal("missing network guard should block self service")
	}

}
