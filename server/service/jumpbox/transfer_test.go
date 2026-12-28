package jumpbox

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func testOpenSSHTransfers(t *testing.T, addr *net.TCPAddr, host ssh.PublicKey, account system.SysUser, inst instance.Instance, password string) {
	for _, tool := range []string{"sftp", "scp"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	t.Setenv("MEDAI_PROJECT_QUOTA", "")
	root := t.TempDir()
	t.Setenv("EVAL_WORKSPACE_ROOT", root)
	dir := instance.WorkDirectory{Name: "medai-tianqi-test", Path: filepath.Join(root, "medai-tianqi-test"), OwnerID: &account.ID, NodeID: uint(*inst.NodeId)}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(dir.Path, 0700))
	db := global.GVA_DB
	must(db.AutoMigrate(&instance.WorkDirectory{}, &transfer.Record{}))
	must(db.Create(&dir).Error)
	must(db.Model(&inst).Update("work_directory_id", dir.ID).Error)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	key, err := ssh.NewPublicKey(pub)
	must(err)
	cred := instance.SSHKey{OwnerID: account.ID, AccountUUID: account.UUID, AuthorityID: account.AuthorityId, Fingerprint: ssh.FingerprintSHA256(key)}
	must(db.Create(&cred).Error)
	block, err := ssh.MarshalPrivateKey(priv, "test")
	must(err)
	write := func(name string, data []byte) string {
		file := filepath.Join(root, name)
		must(os.WriteFile(file, data, 0700))
		return file
	}
	id := write("key", pem.EncodeToMemory(block))
	hosts := write("hosts", []byte(fmt.Sprintf("[127.0.0.1]:%d %s", addr.Port, ssh.MarshalAuthorizedKey(host))))
	ask := write("ask", []byte("#!/bin/sh\necho '"+password+"'\n"))
	target := fmt.Sprintf("inst-%d@127.0.0.1", inst.ID)
	run := func(tool, input string, args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, tool, append([]string{"-F", "/dev/null", "-P", fmt.Sprint(addr.Port), "-i", id, "-oIdentitiesOnly=yes", "-oUserKnownHostsFile=" + hosts, "-oStrictHostKeyChecking=yes"}, args...)...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "SSH_ASKPASS_REQUIRE=force", "SSH_ASKPASS="+ask, "DISPLAY=:0")
		cmd.Stdin = strings.NewReader(input)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", tool, err, out)
		}
	}
	body := bytes.Repeat([]byte("synthetic-private-content\x00"), 32000)
	write("source", body)
	// Without enforced quotas neither protocol can create or replace a file.
	write("medai-tianqi-test/secret.bin", body)
	write("medai-tianqi-test/second.bin", body)
	run("sftp", "get secret.bin result\nbye\n", target)
	run("scp", "", target+":second.bin", "result2")
	for _, file := range []string{"result", "result2", "medai-tianqi-test/secret.bin", "medai-tianqi-test/second.bin"} {
		data, err := os.ReadFile(filepath.Join(root, file))
		must(err)
		if !bytes.Equal(data, body) {
			t.Fatal(file)
		}
	}
	signer, err := ssh.NewSignerFromKey(priv)
	must(err)
	open := func() (*ssh.Client, *sftp.Client) {
		client, err := ssh.Dial("tcp", addr.String(), &ssh.ClientConfig{User: fmt.Sprintf("inst-%d", inst.ID), Auth: []ssh.AuthMethod{ssh.PublicKeys(signer), ssh.Password(password)}, HostKeyCallback: ssh.FixedHostKey(host), Timeout: 5 * time.Second})
		must(err)
		t.Cleanup(func() { client.Close() })
		remote, err := sftp.NewClient(client)
		must(err)
		return client, remote
	}
	conn, remote := open()
	for _, name := range []string{"new.bin", "secret.bin", "second.bin"} {
		if _, err := remote.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC); err == nil {
			t.Fatal("upload without a hard quota accepted", name)
		}
	}
	must(os.Symlink(id, filepath.Join(dir.Path, "outside")))
	for _, name := range []string{"outside", "../key", "/etc/passwd", "/datasets/sample"} {
		if _, err := remote.Open(name); err == nil {
			t.Fatalf("exposed %s", name)
		}
	}
	must(remote.Close())
	conn.Close()
	data, err := os.ReadFile(filepath.Join(dir.Path, "secret.bin"))
	must(err)
	if !bytes.Equal(data, body) {
		t.Fatal("denied upload replaced original")
	}
}
