package jumpbox

import (
	"context"
	"io"
	"strconv"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
	instances "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"golang.org/x/crypto/ssh"
)

// Run inside the verified container's network namespace. No host-side
// resolution, socket dial, published port or SSH-controlled command text.
const loopbackRelay = `
import os, socket, sys, threading
s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
s.settimeout(5)
s.connect(("127.0.0.1", int(sys.argv[1])))
s.settimeout(None)
os.write(1, b"+")
def upload():
    try:
        while True:
            part = os.read(0, 65536)
            if not part:
                s.shutdown(socket.SHUT_WR)
                return
            s.sendall(part)
    except OSError:
        s.close()
threading.Thread(target=upload, daemon=True).start()
while True:
    part = s.recv(65536)
    if not part:
        break
    sys.stdout.buffer.write(part)
    sys.stdout.buffer.flush()
`

func forwardInstancePort(ctx context.Context, incoming ssh.NewChannel, p *ssh.Permissions) {
	reject := func(reason, message string) {
		recordSSH(p, "ssh.forward", "denied", reason)
		_ = incoming.Reject(ssh.Prohibited, message)
	}
	var req struct {
		Host       string
		Port       uint32
		Origin     string
		OriginPort uint32
	}
	if ssh.Unmarshal(incoming.ExtraData(), &req) != nil ||
		(req.Host != "127.0.0.1" && req.Host != "localhost") || req.Port < 1024 || req.Port > 65535 {
		reject("invalid_destination", "Use instance loopback (127.0.0.1 or localhost) and port 1024-65535.")
		return
	}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cli, inst, user, err := AuthorizeExecution(check, p)
	if err != nil || user == "" {
		if cli != nil {
			cli.Close()
		}
		reject("execution_unavailable", "Check instance access, credentials, storage and network isolation.")
		return
	}
	defer cli.Close()
	failed := func() {
		recordSSH(p, "ssh.forward", "failure", "connection_failed")
		_ = incoming.Reject(ssh.ConnectionFailed, "Check Python 3 and the instance loopback listener.")
	}
	cmd := []string{"python3", "-I", "-c", loopbackRelay, strconv.Itoa(int(req.Port))}
	exec, err := cli.ContainerExecCreate(check, *inst.ContainerId, remoteOptions(user, cmd))
	if err != nil {
		failed()
		return
	}
	stream, err := cli.ContainerExecAttach(check, exec.ID, container.ExecStartOptions{})
	if err != nil {
		failed()
		return
	}
	defer stream.Close()
	defer instances.TrackSSHHelper(exec.ID, true)()
	stop := context.AfterFunc(ctx, stream.Close)
	defer stop()

	// Docker multiplexes stdout and stderr. Consume the connect acknowledgement
	// before accepting the SSH channel. Never forward relay diagnostics.
	output, writer := io.Pipe()
	defer output.Close()
	go func() {
		_, err := stdcopy.StdCopy(writer, io.Discard, stream.Reader)
		_ = writer.CloseWithError(err)
	}()
	_ = stream.Conn.SetReadDeadline(time.Now().Add(7 * time.Second))
	var ack [1]byte
	if _, err := io.ReadFull(output, ack[:]); err != nil || ack[0] != '+' {
		failed()
		return
	}
	_ = stream.Conn.SetReadDeadline(time.Time{})
	ch, requests, err := incoming.Accept()
	if err != nil {
		return
	}
	defer ch.Close()
	recordSSH(p, "ssh.forward", "success", "")
	go func() {
		ssh.DiscardRequests(requests)
		stream.Close()
	}()
	go func() {
		_, _ = io.Copy(stream.Conn, ch)
		_ = stream.CloseWrite()
	}()
	_, _ = io.Copy(ch, output)
}
