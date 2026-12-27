package integration

import (
	"net"
	"os"
	"strings"
	"testing"
)

// Only scripts/test-docker-medai-tianqi.sh supplies these offline fixtures.
func (f fileFixture) checkDockerNetwork(t *testing.T, a, b string) {
	if os.Getenv("MEDAI_NETWORK_SOCKET") != "/run/guard.sock" ||
		strings.TrimSpace(dockerOutput(t, "network", "inspect", "--format", `{{index .Labels "medai.fixture"}}`, "medai-isolated")) != "offline" {
		t.Fatal("expected the isolated Docker fixture")
	}
	const listen = `import socket
with socket.create_server(("0.0.0.0",18443)) as s:
    while True:
        c,_=s.accept()
        with c:
            c.sendall(b"fixture")
`
	const connect = `import socket,sys,time
host,port,expected=sys.argv[1:]
for attempt in range(20):
    try:
        c=socket.create_connection((host,int(port)),timeout=1)
    except ConnectionRefusedError:
        if expected!="allow" or attempt==19: raise
        time.sleep(.05)
        continue
    except TimeoutError:
        if expected!="deny": raise
        break
    with c:
        if expected!="allow" or c.makefile("rb").read(7)!=b"fixture":
            raise SystemExit("unexpected response from "+host)
    break
`
	ip := func(name string) string {
		return strings.TrimSpace(dockerOutput(t, "inspect", "--format", `{{(index .NetworkSettings.Networks "medai-isolated").IPAddress}}`, name))
	}
	check := func(source, address, port, want string) {
		t.Helper()
		dockerOutput(t, "exec", source, "python3", "-c", connect, address, port, want)
	}
	for _, name := range []string{a, b} {
		dockerOutput(t, "exec", "-d", name, "python3", "-c", listen)
	}
	for _, pair := range [][2]string{{a, b}, {b, a}} {
		src, dst := pair[0], ip(pair[1])
		if parsed := net.ParseIP(dst); parsed == nil || !strings.HasPrefix(dst, "172.30.17.") {
			t.Fatal("unexpected test peer", dst)
		}
		// Verify from inside the target: replies to the host are also blocked.
		check(pair[1], dst, "18443", "allow")
		check(src, dst, "18443", "deny")
		check(src, "172.30.17.1", "18443", "deny")
		check(src, "192.0.2.10", "8443", "deny")
		check(src, "mirror.test", "443", "allow")
	}
	const route = "/hostSystem/networkPolicy"
	target := map[string]any{"ip": "192.0.2.10", "port": 8443}
	expectFileResponse(t, f.json("POST", route, f.admin, target), 0, nil)
	for _, name := range []string{a, b} {
		check(name, "192.0.2.10", "8443", "allow")
	}
	expectFileResponse(t, f.json("DELETE", route, f.admin, target), 0, nil)
	for _, name := range []string{a, b} {
		check(name, "192.0.2.10", "8443", "deny")
	}
}
