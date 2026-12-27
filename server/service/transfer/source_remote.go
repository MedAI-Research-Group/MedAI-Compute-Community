package transfer

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

var errSource = errors.New("来源不可用、已变更或没有访问权限")
var errProfile = errors.New("来源配置缺失、已变更或不可用，请联系管理员")

type sourceProfile struct {
	Source   string `json:"source"`
	Root     string `json:"root"`
	Address  string `json:"address"`
	User     string `json:"user"`
	KeyFile  string `json:"keyFile"`
	HostKey  string `json:"hostKey"`
	Manifest string `json:"manifest"`
}

func protectedSourceFile(name string, limit int64) ([]byte, error) {
	if !filepath.IsAbs(name) {
		return nil, errProfile
	}
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, errProfile
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, errProfile
	}
	defer f.Close()
	now, err := f.Stat()
	if err != nil || !os.SameFile(info, now) {
		return nil, errProfile
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, errProfile
	}
	return b, nil
}

type remoteSource struct {
	ctx    context.Context
	conn   net.Conn
	client *sftp.Client
	stop   func() bool
}

func (r *remoteSource) Close() error {
	r.stop()
	r.conn.Close()
	if r.client != nil {
		r.client.Close()
	}
	return nil
}

// Reset the idle timeout on every packet so large transfers can make progress.
type sourceConn struct{ net.Conn }

func (c sourceConn) Read(b []byte) (int, error) {
	c.SetReadDeadline(time.Now().Add(45 * time.Second))
	return c.Conn.Read(b)
}
func (c sourceConn) Write(b []byte) (int, error) {
	c.SetWriteDeadline(time.Now().Add(45 * time.Second))
	return c.Conn.Write(b)
}

func connectSource(ctx context.Context, p sourceProfile) (*remoteSource, error) {
	key, err := protectedSourceFile(p.KeyFile, 64<<10)
	if err != nil {
		return nil, errProfile
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return nil, errProfile
	}
	host, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(p.HostKey))
	if err != nil || len(options) != 0 || len(rest) != 0 || p.User == "" {
		return nil, errProfile
	}
	cfg := &ssh.ClientConfig{User: p.User, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: ssh.FixedHostKey(host)}
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", p.Address)
	if err != nil {
		return nil, errSource
	}
	r := &remoteSource{ctx: ctx, conn: conn, stop: context.AfterFunc(ctx, func() { conn.Close() })}
	c, ch, req, err := ssh.NewClientConn(sourceConn{conn}, p.Address, cfg)
	if err != nil {
		r.Close()
		return nil, errSource
	}
	r.client, err = sftp.NewClient(ssh.NewClient(c, ch, req))
	if err != nil {
		r.Close()
		return nil, errSource
	}
	return r, nil
}

// SFTP v3 lacks openat2. The publisher must keep the export immutable.
func (r *remoteSource) stat(name string) (fs.FileInfo, error) {
	current := ""
	var info fs.FileInfo
	for _, part := range strings.Split(strings.TrimPrefix(name, "/"), "/") {
		if part == "" || part == "." || part == ".." || r.ctx.Err() != nil {
			return nil, errSource
		}
		current += "/" + part
		var err error
		info, err = r.client.Lstat(current)
		if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
			return nil, errSource
		}
	}
	return info, nil
}
func (r *remoteSource) open(name string, offset int64) (io.ReadCloser, error) {
	info, err := r.stat(name)
	if err != nil || info.IsDir() || offset < 0 || offset > info.Size() {
		return nil, errSource
	}
	f, err := r.client.Open(name)
	if err != nil {
		return nil, errSource
	}
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		f.Close()
		return nil, errSource
	}
	return f, nil
}
