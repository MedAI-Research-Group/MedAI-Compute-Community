package jumpbox

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"golang.org/x/crypto/ssh"
)

const uploadIDKey = "uploadId"

var (
	uploadLimits       = new(passwordWindow)
	authenticateUpload = transfer.AuthenticateSSH
	serveUpload        = (*transfer.SSHSession).Serve
)

func uploadID(username string) uint {
	raw, ok := strings.CutPrefix(username, "upload-")
	if !ok || raw == "" || raw[0] == '0' {
		return 0
	}
	id, err := utils.ParseComputeID(raw)
	if err != nil {
		return 0
	}
	return id
}

func uploadPermissions(id uint) *ssh.Permissions {
	return &ssh.Permissions{Extensions: map[string]string{uploadIDKey: fmt.Sprint(id)}}
}

func recordUpload(p *ssh.Permissions, action, result, reason string) {
	recordSSHTarget(p, "ssh.upload."+action, result, reason, fmt.Sprintf("transfer/%d", number(p, uploadIDKey)))
}

func loginUpload(meta ssh.ConnMetadata, id uint, password []byte) (*ssh.Permissions, error) {
	p := uploadPermissions(id)
	release, ok := uploadLimits.reserve(meta.RemoteAddr(), id, time.Now())
	if !ok {
		recordUpload(p, "login", "denied", "rate_limited")
		return nil, ssh.ErrNoAuth
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	s, err := authenticateUpload(ctx, id, password)
	if err != nil || ctx.Err() != nil || s == nil || s.ID != id || s.OwnerID == 0 || s.AuthorityID == 0 || s.Binding == "" {
		recordUpload(p, "login", "denied", "invalid_credentials_or_access")
		return nil, ssh.ErrNoAuth
	}
	release()
	p.Extensions["userId"] = fmt.Sprint(s.OwnerID)
	p.Extensions["authorityId"] = fmt.Sprint(s.AuthorityID)
	p.Extensions["uploadBinding"] = s.Binding
	return p, nil
}

// Time out individual blocked operations, leaving server-side validation
// unbounded by the transport idle timeout. Closing the dedicated connection
// also unblocks writes waiting for the peer to enlarge its SSH channel window.
type uploadStream struct {
	channel ssh.Channel
	io.Closer
}

func (s uploadStream) Read(b []byte) (int, error) {
	timer := time.AfterFunc(5*time.Minute, func() { _ = s.Close() })
	defer timer.Stop()
	return s.channel.Read(b)
}

func (s uploadStream) Write(b []byte) (int, error) {
	timer := time.AfterFunc(5*time.Minute, func() { _ = s.Close() })
	defer timer.Stop()
	return s.channel.Write(b)
}

func handleUpload(conn net.Conn, p *ssh.Permissions, channels <-chan ssh.NewChannel, globalRequests <-chan *ssh.Request) {
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	recordUpload(p, "login", "success", "")
	session := &transfer.SSHSession{
		ID: number(p, uploadIDKey), OwnerID: number(p, "userId"),
		AuthorityID: number(p, "authorityId"), Binding: p.Extensions["uploadBinding"],
	}
	ctx, cancel := context.WithCancel(context.Background())
	var channel ssh.Channel
	var requests <-chan *ssh.Request
	var done chan error
	defer func() {
		cancel()
		if done != nil {
			_ = conn.Close()
			<-done
			recordUpload(p, "exec", "failed", "disconnected")
		}
	}()
	denied := false
	deny := func() {
		if !denied {
			recordUpload(p, "request", "denied", "unsupported_request")
			denied = true
		}
	}
	for {
		select {
		case req, ok := <-globalRequests:
			if !ok {
				return
			}
			_ = req.Reply(false, nil)
		case incoming, ok := <-channels:
			if !ok {
				return
			}
			if channel != nil || incoming.ChannelType() != "session" || len(incoming.ExtraData()) != 0 {
				_ = incoming.Reject(ssh.Prohibited, "upload session only")
				deny()
				continue
			}
			var err error
			channel, requests, err = incoming.Accept()
			if err != nil {
				return
			}
		case req, ok := <-requests:
			if !ok {
				return
			}
			var command struct{ Command string }
			if done != nil || req.Type != "exec" || ssh.Unmarshal(req.Payload, &command) != nil || command.Command != "medai-dataset-v1" {
				_ = req.Reply(false, nil)
				deny()
				continue
			}
			if req.Reply(true, nil) != nil {
				return
			}
			_ = conn.SetDeadline(time.Time{})
			done = make(chan error, 1)
			go func() {
				done <- serveUpload(session, ctx, uploadStream{channel: channel, Closer: conn})
			}()
		case err := <-done:
			done = nil
			_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
			var status uint32
			if err != nil {
				status = 1
			}
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
			_ = channel.Close()
			if err != nil {
				recordUpload(p, "exec", "failed", "transfer_failed")
			} else {
				recordUpload(p, "exec", "success", "")
			}
			return
		}
	}
}
