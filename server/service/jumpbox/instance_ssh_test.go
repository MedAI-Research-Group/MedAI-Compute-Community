package jumpbox

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	instances "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	users "github.com/flipped-aurora/gin-vue-admin/server/service/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
	"gorm.io/gorm"
)

func TestInstanceSSHLogin(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "ssh.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	// The client can observe disconnect before the gateway finishes auditing.
	// Match the standalone SQLite pool when changing grants during that write.
	sqlDB.SetMaxOpenConns(1)
	global.GVA_DB = db
	global.GVA_LOG = zap.NewNop()
	if err := db.AutoMigrate(&instance.Activity{}, &instance.IdlePolicy{}, &instance.StorageLimit{}, &system.SysUser{}, &instance.Instance{}, &computenode.ComputeNode{}, &instance.SSHKey{}, &system.SysOperationRecord{}); err != nil {
		t.Fatal(err)
	}
	const password = "TestJumpbox!1"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	user := system.SysUser{UUID: uuid.New(), Username: "owner", Password: string(hash), Enable: 1, AuthorityId: 888}
	readonly := system.SysUser{UUID: uuid.New(), Username: "readonly", Password: string(hash), Enable: 1, AuthorityId: 9002}
	frozen := system.SysUser{UUID: uuid.New(), Username: "frozen", Password: string(hash), Enable: 2, AuthorityId: 888}
	for _, account := range []*system.SysUser{&user, &readonly, &frozen} {
		if err := db.Create(account).Error; err != nil {
			t.Fatal(err)
		}
	}
	var execCreated atomic.Bool
	var exitChecks atomic.Uint32
	var generation atomic.Uint32
	docker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/_ping":
			w.Header().Set("API-Version", "1.44")
		case strings.HasSuffix(r.URL.Path, "/containers/stopped/json"):
			fmt.Fprint(w, `{"Id":"stopped","State":{"Running":false,"Status":"exited"}}`)
		case strings.HasSuffix(r.URL.Path, "/containers/running/json"):
			fmt.Fprintf(w, `{"Id":"running","State":{"Running":true,"Status":"running","StartedAt":"2026-01-01T00:00:%02dZ"}}`, generation.Load())
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/containers/running/exec"):
			var exec struct{ Cmd []string }
			if json.NewDecoder(r.Body).Decode(&exec) != nil || len(exec.Cmd) == 0 || exec.Cmd[0] != "/bin/sh" {
				t.Error("shell cannot start on sh-only image")
				return
			}
			execCreated.Store(true)
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"Id":"test-shell"}`)
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/exec/test-shell/json"):
			if exitChecks.Add(1) == 1 {
				fmt.Fprint(w, `{"Running":true}`)
				return
			}
			fmt.Fprint(w, `{"Running":false,"ExitCode":0}`)
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/exec/test-shell/start"):
			// Drain exec-start JSON before upgrading. Closing a socket with unread
			// input can reset the mock stream before Docker observes EOF.
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				t.Error(err)
				return
			}
			conn, rw, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			fmt.Fprint(rw, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\ncontainer-shell-ready\r\n")
			_ = rw.Flush()
			// The SSH client can send EOF while the shell is exiting.
			_ = conn.(*net.TCPConn).CloseWrite()
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			_, _ = io.Copy(io.Discard, rw)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(docker.Close)
	addr := "tcp://" + strings.TrimPrefix(docker.URL, "http://")
	noTLS := false
	node := computenode.ComputeNode{DockerAddress: &addr, UseTls: &noTLS}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	newInstance := func(owner uint, containerID string, configured bool) instance.Instance {
		t.Helper()
		ownerID, nodeID := int64(owner), int64(node.ID)
		row := instance.Instance{UserId: &ownerID, NodeId: &nodeID, ContainerId: &containerID}
		if configured {
			row.SshPasswordHash = string(hash)
		}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}
	running := newInstance(user.ID, "running", true)
	stopped := newInstance(user.ID, "stopped", true)
	noHash := newInstance(user.ID, "running", false)
	noContainer := newInstance(user.ID, "", true)
	readOnlyInstance := newInstance(readonly.ID, "running", true)
	datasetInstance := newInstance(readonly.ID, "running", true)
	datasetInstance.DatasetMounts = []instance.DatasetMount{{Visibility: instance.DatasetPrivate}}
	if err := db.Save(&datasetInstance).Error; err != nil {
		t.Fatal(err)
	}
	frozenInstance := newInstance(frozen.ID, "running", true)
	deleted := newInstance(user.ID, "running", true)
	if err := db.Delete(&deleted).Error; err != nil {
		t.Fatal(err)
	}

	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	config := serverConfig(signer)
	newKey := func(account system.SysUser) (ssh.Signer, instance.SSHKey) {
		t.Helper()
		_, sk, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		clientKey, err := ssh.NewSignerFromKey(sk)
		if err != nil {
			t.Fatal(err)
		}
		key := instance.SSHKey{OwnerID: account.ID, AccountUUID: account.UUID, AuthorityID: account.AuthorityId, ComputeRole: account.ComputeRole, SessionVersion: account.SessionVersion,
			Fingerprint: ssh.FingerprintSHA256(clientKey.PublicKey())}
		if err := db.Create(&key).Error; err != nil {
			t.Fatal(err)
		}
		return clientKey, key
	}
	ownerKey, credential := newKey(user)
	oldKey, _ := newKey(readonly)
	frozenKey, _ := newKey(frozen)
	jumpbox := &JumpboxService{config: config}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var connections sync.WaitGroup
	connections.Add(1)
	t.Cleanup(func() {
		_ = listener.Close()
		connections.Wait()
	})
	go func() {
		defer connections.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			go func() {
				defer connections.Done()
				jumpbox.handleConnection(conn)
			}()
		}
	}()
	sshUser := func(row instance.Instance) string { return fmt.Sprintf("inst-%d", row.ID) }
	dial := func(username, password string, key ssh.Signer) (*ssh.Client, error) {
		conn, err := net.DialTimeout("tcp", listener.Addr().String(), 3*time.Second)
		if err != nil {
			return nil, err
		}
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
		var auth []ssh.AuthMethod
		if password != "" {
			auth = append(auth, ssh.Password(password))
		}
		if key != nil {
			auth = append([]ssh.AuthMethod{ssh.PublicKeys(key)}, auth...)
		}
		clientConn, channels, requests, err := ssh.NewClientConn(conn, listener.Addr().String(), &ssh.ClientConfig{
			User: username, Auth: auth,
			HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()),
		})
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		return ssh.NewClient(clientConn, channels, requests), nil
	}
	deny := func(name, pass string, key ssh.Signer) {
		t.Helper()
		if client, err := dial(name, pass, key); err == nil {
			client.Close()
			t.Errorf("%s unexpectedly authenticated", name)
		}
	}
	deny(user.Username, password, nil)
	deny(sshUser(running), password, nil)
	deny(sshUser(running), password, oldKey)
	deny(sshUser(running), "WrongPassword9", ownerKey)
	for _, row := range []instance.Instance{noHash, noContainer, deleted, stopped, readOnlyInstance, datasetInstance} {
		deny(sshUser(row), password, ownerKey)
	}
	deny(sshUser(datasetInstance), password, oldKey)
	deny(sshUser(frozenInstance), password, frozenKey)
	if execCreated.Load() {
		t.Fatal("rejected connections created exec")
	}
	connect := func(row instance.Instance, key ssh.Signer) *ssh.Client {
		t.Helper()
		client, err := dial(sshUser(row), password, key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { client.Close() })
		return client
	}
	t.Run("authentication modes", func(t *testing.T) {
		row := newInstance(user.ID, "running", true)
		mode := func(m string) {
			t.Helper()
			if err := db.Model(&row).Update("ssh_auth_mode", m).Error; err != nil {
				t.Fatal(err)
			}
		}
		deny(sshUser(row), "", ownerKey)
		mode(instance.SSHAuthPassword)
		deny(sshUser(row), "WrongPassword9", nil)
		deny(sshUser(row), "", ownerKey)
		byPassword := connect(row, nil)
		mode(instance.SSHAuthKey)
		if ch, err := byPassword.NewSession(); err == nil {
			ch.Close()
			t.Fatal("password session survived change to key only")
		}
		byPassword.Close()
		deny(sshUser(row), password, nil)
		deny(sshUser(row), password, oldKey)
		byKey, err := dial(sshUser(row), "", ownerKey)
		if err != nil {
			t.Fatal(err)
		}
		mode(instance.SSHAuthBoth)
		if ch, err := byKey.NewSession(); err == nil {
			ch.Close()
			t.Fatal("key session survived change to both")
		}
		byKey.Close()
		deny(sshUser(row), "", ownerKey)
		deny(sshUser(row), password, nil)
		connect(row, ownerKey).Close()
		mode("invalid")
		deny(sshUser(row), password, ownerKey)
		for _, bad := range []instance.Instance{stopped, frozenInstance, readOnlyInstance, noHash} {
			if err := db.Model(&bad).Update("ssh_auth_mode", instance.SSHAuthPassword).Error; err != nil {
				t.Fatal(err)
			}
			deny(sshUser(bad), password, nil)
		}
	})
	t.Run("local member", func(t *testing.T) {
		account := system.SysUser{UUID: uuid.New(), Username: "local-member", AuthorityId: 9002, ComputeRole: "member", SessionVersion: 1, LocalSelfService: true}
		if err := db.Create(&account).Error; err != nil {
			t.Fatal(err)
		}
		row := newInstance(account.ID, "running", true)
		key, _ := newKey(account)
		connect(row, key).Close()
		deny(sshUser(running), password, key)
		if err := db.Model(&account).Update("session_version", 2).Error; err != nil {
			t.Fatal(err)
		}
		deny(sshUser(row), password, key)
	})
	t.Run("administrator Remote-SSH", func(t *testing.T) {
		testAdminRemoteSSH(t, user, newInstance(user.ID, "project", true), ownerKey, password, dial)
	})
	t.Run("OpenSSHTransfers", func(t *testing.T) {
		testOpenSSHTransfers(t, listener.Addr().(*net.TCPAddr), signer.PublicKey(), user, running, password)
	})
	client := connect(running, ownerKey)
	session, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	_, reports, reportErr := instances.IdleReports(context.Background(), 0, time.Now())
	connected := false
	for _, r := range reports {
		if r.InstanceID == running.ID && r.Sessions == 1 && r.LastUsed != nil {
			connected = true
		}
	}
	if reportErr != nil || !connected {
		t.Fatal("authenticated SSH activity unavailable", reportErr)
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Shell(); err != nil {
		t.Fatal(err)
	}
	if out, err := io.ReadAll(stdout); err != nil || !strings.Contains(string(out), "container-shell-ready") || !execCreated.Load() {
		t.Fatalf("shell: %q %v", out, err)
	}
	if err := session.Wait(); err != nil {
		t.Fatalf("missing or incorrect container exit status: %v", err)
	}
	if _, err := client.Dial("tcp", "127.0.0.1:22"); err == nil {
		t.Fatal("host forwarding allowed")
	}
	if err := db.Delete(&credential).Error; err != nil {
		t.Fatal(err)
	}
	deny(sshUser(running), password, ownerKey)
	if _, err := client.NewSession(); err == nil {
		t.Fatal("revoked connection opened another channel")
	}
	restartKey, _ := newKey(user)
	beforeRestart := connect(running, restartKey)
	generation.Add(1)
	if _, err := beforeRestart.NewSession(); err == nil {
		t.Fatal("old SSH connection survived a stop/start between rechecks")
	}
	connect(running, restartKey).Close()

	var version atomic.Uint64
	version.Store(1)
	pulse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Sub string }
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "invalid", 400)
			return
		}
		fmt.Fprintf(w, `{"sub":%q,"compute_role":"member","session_version":%d}`, body.Sub, version.Load())
	}))
	t.Cleanup(pulse.Close)
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", pulse.URL+"/verify")
	t.Setenv("MEDAI_PULSE_SSO_SECRET", strings.Repeat("x", 32))
	member := func(name string) (system.SysUser, ssh.Signer) {
		account := system.SysUser{UUID: uuid.New(), Username: name, Enable: 1, AuthorityId: 9002, ExternalSub: &name, ComputeRole: "member", SessionVersion: 1}
		if err := db.Create(&account).Error; err != nil {
			t.Fatal(err)
		}
		key, _ := newKey(account)
		return account, key
	}
	a, ka := member("a")
	b, kb := member("b")
	plain := newInstance(a.ID, "running", true)
	for _, authority := range []uint{9001, 9002} {
		if err := db.Create(&system.SysAuthority{AuthorityId: authority}).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, role := range []string{"disabled", "readonly"} {
		t.Run("SSH grant revoked by "+role, func(t *testing.T) {
			account, key := member("revoked-" + role)
			row := newInstance(account.ID, "running", true)
			connect(row, key).Close()
			var revoke atomic.Bool
			status := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !revoke.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
				} else if role == "disabled" {
					w.WriteHeader(http.StatusUnauthorized)
				} else {
					fmt.Fprintf(w, `{"sub":%q,"compute_role":"readonly","session_version":1}`, *account.ExternalSub)
				}
			}))
			defer status.Close()
			t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", status.URL+"/verify")
			connect(row, key).Close()
			revoke.Store(true)
			if role == "readonly" {
				// A Pulse role change alone cannot withdraw a local grant.
				connect(row, key).Close()
				if err := users.UserServiceApp.SetUserAuthorities(888, account.ID, []uint{9001}); err != nil {
					t.Fatal(err)
				}
			}
			deny(sshUser(row), password, key)
			t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", pulse.URL+"/verify")
			if role == "readonly" {
				if err := users.UserServiceApp.SetUserAuthorities(888, account.ID, []uint{9002}); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := db.First(&account, account.ID).Error; err != nil || !account.PulseDisabled {
					t.Fatalf("Pulse suspension was not recorded: %v", err)
				}
				if err := db.Transaction(func(tx *gorm.DB) error {
					return utils.StorePulseGrant(tx, &account, account.SessionVersion, true)
				}); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.First(&account, account.ID).Error; err != nil || !account.ComputeAccessEnabled() || account.ComputeRole != "member" {
				t.Fatalf("member access was not restored: %v", err)
			}
			deny(sshUser(row), password, key)
			connect(plain, ka).Close()
		})
	}
	private := newInstance(b.ID, "running", true)
	public := newInstance(a.ID, "running", true)
	private.DatasetMounts = []instance.DatasetMount{{Visibility: instance.DatasetPrivate}}
	public.DatasetMounts = []instance.DatasetMount{{Visibility: instance.DatasetPublic}}
	for _, row := range []*instance.Instance{&private, &public} {
		if err := db.Save(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	deny(sshUser(plain), password, kb)
	deny(sshUser(private), password, ka)
	deny(sshUser(private), password, ownerKey)
	execCreated.Store(false)
	ungranted, _ := member("ungranted")
	ungranted.ComputeRole = ""
	ungrantedKey, _ := newKey(ungranted)
	deny(sshUser(newInstance(ungranted.ID, "running", true)), password, ungrantedKey)
	// Registered personal keys must keep working during a Pulse outage.
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", "")
	plainConn := connect(plain, ka)
	checkRemoteDestinations(t, plainConn)
	bootstrap, err := plainConn.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := bootstrap.CombinedOutput("sh"); err == nil || !strings.Contains(string(out), "隔离") || execCreated.Load() {
		t.Fatalf("unverified remote bootstrap: %q %v", out, err)
	}
	privateConn := connect(private, kb)
	publicConn := connect(public, ka)
	session, err = plainConn.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err = session.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Shell(); err != nil {
		t.Fatal(err)
	}
	if out, err := io.ReadAll(stdout); err != nil || execCreated.Load() || !strings.Contains(string(out), "隔离") {
		t.Fatalf("unverified member exec: %q %v", out, err)
	}
	last, err := LastSSHLogin(context.Background(), plain.ID)
	if err != nil || last == nil || last.ActorID != a.ID || last.CreatedAt.IsZero() {
		t.Fatalf("last login: %v %v", last, err)
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte("NewPassword42"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&plain).Update("ssh_password_hash", string(newHash)).Error; err != nil {
		t.Fatal(err)
	}
	deny(sshUser(plain), password, ka)
	if _, err := plainConn.NewSession(); err == nil {
		t.Fatal("reset did not invalidate connection")
	}
	if err := db.Model(&b).Update("enable", 2).Error; err != nil {
		t.Fatal(err)
	}
	deny(sshUser(private), password, kb)
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", pulse.URL+"/verify")
	version.Store(2)
	connect(public, ka).Close()
	if _, err := publicConn.NewSession(); err == nil {
		t.Fatal("old connection inherited a new grant")
	}
	if err := db.Model(&b).Updates(map[string]any{"enable": 1, "uuid": uuid.New()}).Error; err != nil {
		t.Fatal(err)
	}
	connect(private, kb).Close()
	if _, err := privateConn.NewSession(); err == nil {
		t.Fatal("reactivation revived an old connection")
	}
	if err := db.Where("owner_id = ?", b.ID).Delete(&instance.SSHKey{}).Error; err != nil {
		t.Fatal(err)
	}
	deny(sshUser(private), password, kb)
	done := make(chan struct{})
	go func() {
		for _, c := range []*ssh.Client{client, plainConn, privateConn, publicConn} {
			c.Wait()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(18 * time.Second):
		t.Fatal("revoked connections outlived recheck")
	}
}

func TestPasswordRateLimit(t *testing.T) {
	var w passwordWindow
	now := time.Now()
	ip := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
	for range 50 {
		release, ok := w.reserve(ip, 1, now)
		if !ok {
			t.Fatal("successful checks consumed failure quota")
		}
		release()
	}
	for i := range 10 {
		ip.Port = i + 1
		if _, ok := w.reserve(ip, 1, now); !ok {
			t.Fatal("premature rate limit")
		}
	}
	if _, ok := w.reserve(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 2)}, 1, now); ok {
		t.Fatal("target limit did not apply across addresses")
	}
	for i := range 30 {
		if _, ok := w.reserve(ip, uint(2+i), now); !ok {
			t.Fatal("unexpected address limit")
		}
	}
	if _, ok := w.reserve(ip, 44, now); ok {
		t.Fatal("address limit did not apply across targets")
	}
	if _, ok := w.reserve(ip, 1, now.Add(time.Minute)); !ok {
		t.Fatal("expired window still active")
	}
}
