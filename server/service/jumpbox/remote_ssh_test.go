package jumpbox

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/moby/moby/api/pkg/stdcopy"
	"golang.org/x/crypto/ssh"
)

// Exercise real SSH handshakes and channels. The synthetic Docker endpoint
// returns fixed bootstrap and relay output without executing any commands.
func testAdminRemoteSSH(t *testing.T, owner system.SysUser, row instance.Instance, key ssh.Signer, password string,
	dial func(string, string, ssh.Signer) (*ssh.Client, error)) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	t.Setenv("EVAL_WORKSPACE_ROOT", root)
	t.Setenv("MEDAI_PROJECT_QUOTA", "")
	uid := 1000000 + int(owner.ID)
	user := fmt.Sprintf("%d:%d", uid, uid)
	path := filepath.Join(root, "medai-tianqi-project")
	must(os.Mkdir(path, 0700))
	if err := os.Chown(path, uid, uid); errors.Is(err, os.ErrPermission) {
		t.Skip("requires chown for a personal workspace")
	} else {
		must(err)
	}
	db := global.GVA_DB
	must(db.AutoMigrate(&instance.RuntimeIdentity{}, &instance.WorkDirectory{}))
	addr := "unix:///var/run/docker.sock"
	node := computenode.ComputeNode{DockerAddress: &addr, UseTls: new(false)}
	must(db.Create(&node).Error)
	must(db.Create(&instance.RuntimeIdentity{OwnerID: owner.ID, AccountUUID: owner.UUID.String(), UnixID: uid}).Error)
	dir := instance.WorkDirectory{Name: "project", Path: path, NodeID: node.ID, OwnerID: &owner.ID, RuntimeID: &uid}
	must(db.Create(&dir).Error)
	must(db.Model(&row).Updates(map[string]any{"node_id": node.ID, "work_directory_id": dir.ID}).Error)

	socket := filepath.Join(root, "engine")
	t.Setenv("MEDAI_ENGINE_SOCKET", socket)
	t.Setenv("MEDAI_NETWORK_SOCKET", socket)
	ln, err := net.Listen("unix", socket)
	must(err)
	var generation atomic.Int32
	var blocked atomic.Bool
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/":
			fmt.Fprintf(w, `{"ready":%t,"dns":"192.0.2.53"}`, !blocked.Load())
		case r.URL.Path == "/_ping":
			w.Header().Set("API-Version", "1.44")
		case strings.HasSuffix(r.URL.Path, "/networks/medai-isolated"):
			fmt.Fprint(w, `{"Name":"medai-isolated","Id":"net","Driver":"bridge","IPAM":{"Config":[{"Subnet":"172.30.17.0/24"}]},"Options":{"com.docker.network.bridge.name":"br-medai17","com.docker.network.bridge.enable_icc":"false"}}`)
		case strings.HasSuffix(r.URL.Path, "/containers/project/json"):
			fmt.Fprintf(w, `{"Id":"project","State":{"Running":true,"Status":"running","StartedAt":"2026-01-01T00:00:%02dZ"},
				"Config":{"User":%q},"Mounts":[{"Type":"bind","Source":%q,"Destination":"/data","RW":true}],
				"HostConfig":{"NetworkMode":"medai-isolated","Dns":["192.0.2.53"],"SecurityOpt":["no-new-privileges=true"],"CapDrop":["ALL"],"RestartPolicy":{"Name":"no"}},
				"NetworkSettings":{"Networks":{"medai-isolated":{"NetworkID":"net"}}}}`, generation.Load(), user, path)
		case strings.HasSuffix(r.URL.Path, "/containers/project/exec"):
			var opts struct {
				User, WorkingDir string
				Cmd              []string
			}
			if json.NewDecoder(r.Body).Decode(&opts) != nil || opts.User != user || opts.WorkingDir != "/data" || len(opts.Cmd) == 0 {
				t.Error("remote exec did not use the verified workspace identity")
				w.WriteHeader(400)
				return
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"Id":%q}`, opts.Cmd[0])
		case strings.HasSuffix(r.URL.Path, "/exec/sh/start"), strings.HasSuffix(r.URL.Path, "/exec/python3/start"):
			_, _ = io.Copy(io.Discard, r.Body)
			conn, rw, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			fmt.Fprint(rw, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			payload := "+relay"
			if strings.HasSuffix(r.URL.Path, "/exec/sh/start") {
				payload = "bootstrap"
			}
			header := [8]byte{byte(stdcopy.Stdout)}
			binary.BigEndian.PutUint32(header[4:], uint32(len(payload)))
			_, _ = rw.Write(header[:])
			_, _ = rw.WriteString(payload)
			_ = rw.Flush()
		case strings.HasSuffix(r.URL.Path, "/exec/sh/json"):
			fmt.Fprint(w, `{"Running":false,"ExitCode":0}`)
		default:
			http.NotFound(w, r)
		}
	})}
	go srv.Serve(ln)
	defer srv.Close()
	previous, enabled := jumpboxService, global.GVA_CONFIG.Jumpbox.Enabled
	defer func() { jumpboxService, global.GVA_CONFIG.Jumpbox.Enabled = previous, enabled }()
	jumpboxService = &JumpboxService{fingerprint: "fixture"}
	jumpboxService.running.Store(true)
	global.GVA_CONFIG.Jumpbox.Enabled = true
	checkChannels := func(client *ssh.Client) {
		t.Helper()
		session, err := client.NewSession()
		must(err)
		out, err := session.Output("sh")
		must(err)
		if string(out) != "bootstrap" {
			t.Fatal("missing bootstrap output")
		}
		conn, err := client.Dial("tcp", "127.0.0.1:40123")
		must(err)
		defer conn.Close()
		out, err = io.ReadAll(conn)
		must(err)
		if string(out) != "relay" {
			t.Fatal("missing forwarded data")
		}
	}
	claims := &request.CustomClaims{BaseClaims: request.BaseClaims{ID: owner.ID, UUID: owner.UUID, AuthorityId: owner.AuthorityId}}
	for _, mode := range []string{instance.SSHAuthPassword, instance.SSHAuthKey, instance.SSHAuthBoth} {
		must(db.Model(&row).Update("ssh_auth_mode", mode).Error)
		target, err := RemoteSSHProject(t.Context(), claims, row.ID)
		must(err)
		if !target.Ready || target.Username == "" {
			t.Fatalf("%s: no admin target: %s", mode, target.Reason)
		}
		pass, signer := password, key
		if mode == instance.SSHAuthKey {
			pass = ""
		} else if mode == instance.SSHAuthPassword {
			signer = nil
		}
		client, err := dial(target.Username, pass, signer)
		must(err)
		checkChannels(client)
		if mode == instance.SSHAuthPassword {
			direct, err := dial(fmt.Sprintf("inst-%d", row.ID), pass, nil)
			must(err)
			checkChannels(direct)
			blocked.Store(true)
			checkRemoteDestinations(t, direct)
			direct.Close()
			blocked.Store(false)
		}
		generation.Add(1)
		if ch, err := client.NewSession(); err == nil {
			ch.Close()
			t.Fatal("administrator connection survived a restart")
		}
		client.Close()
		if stale, err := dial(target.Username, pass, signer); err == nil {
			stale.Close()
			t.Fatal("stale administrator alias survived a restart")
		}
	}
}

func checkRemoteDestinations(t *testing.T, client *ssh.Client) {
	t.Helper()
	for _, target := range []string{"192.0.2.1:40123", "127.0.0.1:22", "localhost.example:40123", "127.0.0.1:40123", "localhost:40123"} {
		conn, err := client.Dial("tcp", target)
		if err == nil {
			conn.Close()
			t.Fatalf("unverified instance reached %s", target)
		}
		var rejected *ssh.OpenChannelError
		if !errors.As(err, &rejected) || rejected.Reason != ssh.Prohibited {
			t.Fatalf("expected explicit policy rejection for %s, got %v", target, err)
		}
		allowedDestination := target == "127.0.0.1:40123" || target == "localhost:40123"
		if strings.Contains(rejected.Message, "instance access") != allowedDestination {
			t.Fatalf("wrong recovery instructions for %s: %v", target, err)
		}
	}
}
