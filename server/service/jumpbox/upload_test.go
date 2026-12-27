package jumpbox

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"github.com/glebarez/sqlite"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
	"gorm.io/gorm"
)

func TestUploadUsername(t *testing.T) {
	for _, name := range []string{"upload-", "upload-0", "upload-01", "upload-+1", "upload--1", "upload-1 ", "upload-1/a", "upload-18446744073709551616", "inst-1"} {
		if uploadID(name) != 0 {
			t.Errorf("accepted %q", name)
		}
	}
	if uploadID("upload-12") != 12 || targetID("upload-12") != 0 {
		t.Fatal("upload and instance usernames must be disjoint")
	}
}

func TestUploadSSH(t *testing.T) {
	// Deliberately migrate only the audit table. Uploads must work without
	// instances, SSH keys, compute nodes or a Docker service.
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "upload.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	pool.SetMaxOpenConns(1)
	if err := db.AutoMigrate(&system.SysOperationRecord{}); err != nil {
		t.Fatal(err)
	}
	oldDB, oldLog := global.GVA_DB, global.GVA_LOG
	oldAuth, oldServe := authenticateUpload, serveUpload
	oldLimits := uploadLimits
	uploadLimits = new(passwordWindow)
	t.Cleanup(func() {
		global.GVA_DB, global.GVA_LOG = oldDB, oldLog
		authenticateUpload, serveUpload = oldAuth, oldServe
		uploadLimits = oldLimits
	})
	global.GVA_DB, global.GVA_LOG = db, zap.NewNop()
	const secret = "temporary-upload-code"
	authenticated := transfer.SSHSession{ID: 72, OwnerID: 13, AuthorityID: system.MedAIMemberAuthority, Binding: "private-binding"}
	authenticateUpload = func(ctx context.Context, id uint, password []byte) (*transfer.SSHSession, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("unbounded authentication")
		}
		if id != authenticated.ID || string(password) != secret {
			return nil, ssh.ErrNoAuth
		}
		return &authenticated, nil
	}
	cancelled := make(chan struct{})
	serveUpload = func(s *transfer.SSHSession, ctx context.Context, stream io.ReadWriter) error {
		if s.ID != authenticated.ID || s.OwnerID != authenticated.OwnerID || s.AuthorityID != authenticated.AuthorityID || s.Binding != authenticated.Binding {
			t.Error("lost authenticated upload binding")
		}
		var b [1]byte
		if _, err := io.ReadFull(stream, b[:]); err != nil {
			return err
		}
		switch b[0] {
		case '1':
			_, err := io.WriteString(stream, "uploaded")
			return err
		case '2':
			_, _ = io.WriteString(stream, "waiting")
			<-ctx.Done()
			close(cancelled)
			return ctx.Err()
		default:
			return errors.New("/private/dataset")
		}
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	service := &JumpboxService{config: serverConfig(signer)}
	var connections sync.WaitGroup
	t.Cleanup(connections.Wait)
	dial := func(user string, auth ssh.AuthMethod) (*ssh.Client, error) {
		t.Helper()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		address := listener.Addr().String()
		raw, err := net.DialTimeout("tcp", address, 3*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = raw.Close() })
		_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
		peer, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		connections.Add(1)
		go func() {
			defer connections.Done()
			service.handleConnection(peer)
		}()
		conn, channels, requests, err := ssh.NewClientConn(raw, address, &ssh.ClientConfig{
			User: user, Auth: []ssh.AuthMethod{auth}, HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()),
		})
		if err != nil {
			return nil, err
		}
		return ssh.NewClient(conn, channels, requests), nil
	}
	for _, auth := range []ssh.AuthMethod{ssh.Password("wrong"), ssh.PublicKeys(signer)} {
		if client, err := dial("upload-72", auth); err == nil {
			_ = client.Close()
			t.Fatal("invalid upload credentials accepted")
		}
	}
	open := func() (*ssh.Client, *ssh.Session) {
		t.Helper()
		client, err := dial("upload-72", ssh.Password(secret))
		if err != nil {
			t.Fatal(err)
		}
		s, err := client.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		return client, s
	}
	client, session := open()
	if ok, _, err := client.SendRequest("tcpip-forward", true, nil); err != nil || ok {
		t.Fatal("forwarding request was not rejected", err)
	}
	for _, kind := range []string{"session", "direct-tcpip", "direct-streamlocal@openssh.com"} {
		if _, _, err := client.OpenChannel(kind, nil); err == nil {
			t.Fatalf("additional %s accepted", kind)
		}
	}
	command := func(s string) []byte { return ssh.Marshal(struct{ Command string }{s}) }
	for _, req := range []struct {
		kind string
		data []byte
	}{
		{"pty-req", nil}, {"shell", nil}, {"subsystem", command("sftp")},
		{"exec", command("medai-dataset-v1 /private/dataset")},
		{"exec", append(command("medai-dataset-v1"), 0)},
	} {
		if ok, err := session.SendRequest(req.kind, true, req.data); err != nil || ok {
			t.Fatalf("%s was not rejected: %v", req.kind, err)
		}
	}
	session.Stdin = strings.NewReader("1")
	if out, err := session.Output("medai-dataset-v1"); err != nil || string(out) != "uploaded" {
		t.Fatalf("upload output %q, error %v", out, err)
	}
	_ = client.Close()
	client, session = open()
	session.Stdin = strings.NewReader("0")
	out, err := session.CombinedOutput("medai-dataset-v1")
	var exit *ssh.ExitError
	if !errors.As(err, &exit) || exit.ExitStatus() != 1 || len(out) != 0 {
		t.Fatalf("unexpected failure response %q, error %v", out, err)
	}
	_ = client.Close()
	client, session = open()
	session.Stdin = strings.NewReader("2")
	stdout, err := session.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Start("medai-dataset-v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(stdout, make([]byte, len("waiting"))); err != nil {
		t.Fatal(err)
	}
	if ok, err := session.SendRequest("exec", true, command("medai-dataset-v1")); err != nil || ok {
		t.Fatal("second exec was not rejected", err)
	}
	_ = client.Close()
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("disconnect did not cancel transfer")
	}
	connections.Wait()
	if service.active.Load() != 0 {
		t.Fatal("upload connection leaked")
	}
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
	for range 10 {
		_, _ = uploadLimits.reserve(addr, authenticated.ID, time.Now())
	}
	if client, err := dial("upload-72", ssh.Password(secret)); err == nil {
		_ = client.Close()
		t.Fatal("upload rate limit not enforced")
	}
	connections.Wait()
	var records []system.SysOperationRecord
	if err := db.Find(&records).Error; err != nil {
		t.Fatal(err)
	}
	var success, denied, failed, limited bool
	for _, row := range records {
		event := row.ComputeEvent
		data, err := json.Marshal(event)
		if err != nil || strings.Contains(string(data), secret) || strings.Contains(string(data), authenticated.Binding) || strings.Contains(string(data), "/private/") {
			t.Fatal("unsafe audit event")
		}
		if event.InstanceID != 0 || event.Target != "transfer/72" || !strings.HasPrefix(event.Action, "ssh.upload.") {
			t.Fatal("upload audited as instance access")
		}
		if event.Action == "ssh.upload.login" && event.Result == "denied" {
			denied = event.ActorID == 0 && event.OwnerID == 0
			limited = limited || event.Reason == "rate_limited"
		}
		if event.Action == "ssh.upload.exec" {
			if event.ActorID != authenticated.OwnerID || event.OwnerID != authenticated.OwnerID {
				t.Fatal("wrong audit identity")
			}
			success = success || event.Result == "success"
			failed = failed || event.Reason == "transfer_failed"
		}
	}
	if !success || !denied || !failed || !limited {
		t.Fatalf("missing upload audit events: success=%v denied=%v failed=%v limited=%v", success, denied, failed, limited)
	}
}
