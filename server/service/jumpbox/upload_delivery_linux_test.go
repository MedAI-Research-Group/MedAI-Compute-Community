package jumpbox

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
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

func TestSSHDatasetClient(t *testing.T) {
	openssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("OpenSSH client unavailable")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(root, "jobs.db")), &gorm.Config{})
	must(err)
	pool, err := db.DB()
	must(err)
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	must(db.AutoMigrate(&system.SysUser{}, &system.SysOperationRecord{}, &transfer.Record{}))
	oldDB, oldLog, oldLimits, oldServe := global.GVA_DB, global.GVA_LOG, uploadLimits, serveUpload
	defer func() {
		global.GVA_DB, global.GVA_LOG, uploadLimits, serveUpload = oldDB, oldLog, oldLimits, oldServe
	}()
	global.GVA_DB, global.GVA_LOG, uploadLimits = db, zap.NewNop(), new(passwordWindow)
	member := system.SysUser{Username: "member", Enable: 1, AuthorityId: system.MedAIMemberAuthority,
		ComputeRole: "member", LocalSelfService: true, SessionVersion: 1}
	must(db.Create(&member).Error)
	job, err := transfer.Action(t.Context(), member.ID, false, transfer.Request{
		Action: "submit", Source: "ssh", Kind: "dataset", Confirmed: true,
		Name: "MRI", Version: "1", Reason: "validation",
	})
	must(err)
	if job.State != "preparing" || job.SSHCode == "" {
		t.Fatal("missing SSH upload grant")
	}

	source := filepath.Join(root, "test dataset")
	must(os.MkdirAll(filepath.Join(source, "扫描"), 0700))
	header := []byte("subject\n001\n")
	body := bytes.Repeat([]byte("synthetic\x00\xff"), 210000)
	must(os.WriteFile(filepath.Join(source, "index.csv"), header, 0600))
	must(os.WriteFile(filepath.Join(source, "扫描/01.bin"), body, 0600))
	want := []transfer.File{
		{Path: "index.csv", Size: int64(len(header)), SHA256: fmt.Sprintf("%x", sha256.Sum256(header))},
		{Path: "扫描/01.bin", Size: int64(len(body)), SHA256: fmt.Sprintf("%x", sha256.Sum256(body))},
	}
	// Use the real grant and SSH dispatch. Simulate approval and a partial
	// first file here so this client test requires no kernel project quota.
	delivered := false
	serveUpload = func(s *transfer.SSHSession, _ context.Context, stream io.ReadWriter) error {
		if s.ID != job.ID || s.OwnerID != member.ID || s.AuthorityID != member.AuthorityId {
			return fmt.Errorf("unexpected upload identity")
		}
		reader := bufio.NewReader(stream)
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return err
		}
		var manifest transfer.Request
		if json.Unmarshal(line, &manifest) != nil || !manifest.Folder || !slices.Equal(manifest.Files, want) {
			t.Error("unexpected dataset manifest")
			return fmt.Errorf("invalid manifest")
		}
		if _, err := io.WriteString(stream, "{\"status\":\"waiting\"}\n{\"status\":\"ready\",\"offsets\":[3,0]}\n"); err != nil {
			return err
		}
		got, err := io.ReadAll(io.LimitReader(reader, int64(len(header)+len(body))))
		if err != nil {
			return err
		}
		if !bytes.HasPrefix(got, header[3:]) || !bytes.Equal(got[len(header)-3:], body) {
			t.Error("wrong resumed dataset bytes")
			return fmt.Errorf("invalid body")
		}
		_, err = io.WriteString(stream, "{\"status\":\"done\"}\n")
		delivered = err == nil
		return err
	}

	_, key, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	signer, err := ssh.NewSignerFromKey(key)
	must(err)
	service := &JumpboxService{config: serverConfig(signer)}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	must(err)
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	write := func(name, data string, mode os.FileMode) {
		t.Helper()
		must(os.WriteFile(filepath.Join(root, name), []byte(data), mode))
	}
	// OpenSSH resolves ~/.ssh via passwd even with HOME overridden.
	write("known_hosts", fmt.Sprintf("[127.0.0.1]:%d %s", port, ssh.MarshalAuthorizedKey(signer.PublicKey())), 0600)
	write("ssh", `#!/bin/sh
exec "$OPENSSH" -o UserKnownHostsFile=./known_hosts -o GlobalKnownHostsFile=/dev/null -o UpdateHostKeys=no "$@"
`, 0700)
	write("code", job.SSHCode+"\n", 0600)
	write("askpass", `#!/bin/sh
case "$1" in
    *password*) IFS= read -r code < "$HOME/code" && printf '%s\n' "$code" ;;
    *) exit 1 ;;
esac
`, 0700)
	client, err := filepath.Abs("../../../web/src/view/transfers/sshUpload.py")
	must(err)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-IB", "-c", `
import pathlib, runpy, sys
runpy.run_path(sys.argv[1])["upload"](pathlib.Path(sys.argv[2]), "127.0.0.1", *sys.argv[3:])
`, client, source, fmt.Sprint(port), fmt.Sprint(job.ID), ssh.FingerprintSHA256(signer.PublicKey()))
	cmd.Dir = root
	cmd.Env = []string{"HOME=" + root, "PATH=" + root, "OPENSSH=" + openssh, "DISPLAY=:0",
		"SSH_ASKPASS_REQUIRE=force", "SSH_ASKPASS=" + filepath.Join(root, "askpass")}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
		defer stop()
		service.handleConnection(conn)
	}()
	out, err := cmd.CombinedOutput()
	_ = listener.Close()
	cancel()
	<-done
	if err != nil || !delivered || !bytes.Contains(out, []byte("等待网页审批")) {
		t.Fatalf("dataset client: %v, delivered=%v, output: %s", err, delivered,
			bytes.ReplaceAll(out, []byte(job.SSHCode), []byte("[redacted]")))
	}
}
