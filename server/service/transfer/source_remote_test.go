package transfer

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type countedReads struct {
	sftp.FileReader
	reads atomic.Int32
}

func (c *countedReads) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	c.reads.Add(1)
	return c.FileReader.Fileread(r)
}

func fakeSource(t *testing.T) (sourceProfile, *countedReads) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "test")
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(t.TempDir(), "key")
	if err = os.WriteFile(keyFile, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(meta ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if meta.User() != "reader" || !bytes.Equal(k.Marshal(), signer.PublicKey().Marshal()) {
			return nil, os.ErrPermission
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	handlers := sftp.InMemHandler()
	counter := &countedReads{FileReader: handlers.FileGet}
	handlers.FileGet = counter
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, channels, requests, err := ssh.NewServerConn(conn, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(requests)
				for ch := range channels {
					stream, reqs, err := ch.Accept()
					if err != nil {
						return
					}
					for req := range reqs {
						if req.Type != "subsystem" {
							req.Reply(false, nil)
							continue
						}
						req.Reply(true, nil)
						server := sftp.NewRequestServer(stream, handlers)
						_ = server.Serve()
						server.Close()
						break
					}
				}
			}()
		}
	}()
	return sourceProfile{Source: "remote", Root: "/published", Address: listener.Addr().String(), User: "reader", KeyFile: keyFile, HostKey: string(ssh.MarshalAuthorizedKey(signer.PublicKey()))}, counter
}

func TestControlledSFTP(t *testing.T) {
	p, reads := fakeSource(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	remote, err := connectSource(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	if err = remote.client.Mkdir(p.Root); err != nil {
		t.Fatal(err)
	}
	file, err := remote.client.Create("/published/a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	file.Close()
	if err = remote.client.Symlink("/published", "/link"); err != nil {
		t.Fatal(err)
	}
	if _, err = remote.stat("/link/a"); err == nil {
		t.Fatal("intermediate link accepted")
	}
	info, err := remote.stat("/published/a")
	if err != nil || info.Size() != 3 || reads.reads.Load() != 0 {
		t.Fatalf("metadata opened payload or failed: %v", err)
	}
	f, err := remote.open("/published/a", 1)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(f)
	f.Close()
	if err != nil || string(got) != "bc" {
		t.Fatalf("resume: %q %v", got, err)
	}
	other, _ := fakeSource(t)
	p.HostKey = other.HostKey
	if bad, err := connectSource(ctx, p); err == nil {
		bad.Close()
		t.Fatal("changed host accepted")
	}
	cancel()
	if _, err = remote.stat("/published/a"); err == nil {
		t.Fatal("cancelled connection still available")
	}
}
