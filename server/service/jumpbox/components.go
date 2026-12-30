package jumpbox

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"io"
	"os"
	"regexp"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/flipped-aurora/gin-vue-admin/server/service/devcomponents"
	instances "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
	"golang.org/x/crypto/ssh"
)

//go:embed install-vscode.sh
var installScript string

var commitLine = regexp.MustCompile(`(?m)^COMMIT_ID="([a-f0-9]{40})"\r?$`)

func installerVersion(header []byte) (string, string) {
	m := commitLine.FindSubmatch(header)
	if m == nil || !bytes.Contains(header, []byte("VSCODE_AGENT_FOLDER=")) {
		return "", ""
	}
	switch {
	case bytes.Contains(header, []byte(`QUALITY="stable"`)) && bytes.Contains(header, []byte(`CLI_NAME_IN_ARCHIVE="code"`)):
		return string(m[1]), "exec"
	case bytes.Contains(header, []byte(`SERVER_APP_NAME="code-server"`)) && bytes.Contains(header, []byte("ALLOW_CLIENT_DOWNLOAD=")):
		return string(m[1]), "classic"
	}
	return "", ""
}

// Read only a bounded prefix of the authenticated install stream. Forward all
// bytes unchanged, including split SSH packets. Never log or persist the input.
func installerInput(src io.Reader, timeout time.Duration) (io.ReadCloser, string, string) {
	replay, w := io.Pipe()
	ready := make(chan [2]string, 1)
	stop := make(chan struct{})
	go func() {
		defer w.Close()
		var buf [4096]byte
		n := 0
		for n < len(buf) {
			count, err := src.Read(buf[n:])
			n += count
			id, mode := installerVersion(buf[:n])
			if id != "" || err != nil || n == len(buf) {
				ready <- [2]string{id, mode}
				break
			}
			select {
			case <-stop:
				_, _ = w.Write(buf[:n])
				return
			default:
			}
		}
		_, _ = w.Write(buf[:n])
	}()
	var result [2]string
	select {
	case result = <-ready:
	case <-time.After(timeout):
	}
	close(stop)
	return struct {
		io.Reader
		io.Closer
	}{io.MultiReader(replay, src), replay}, result[0], result[1]
}

// The transfer is into a process inside the container, never a host write
// through a member-controlled workspace path. Its output is not SSH protocol.
func componentExec(ctx context.Context, cli *engine.Client, container, user, id, mode, part string, input io.Reader) uint32 {
	opts := remoteOptions(user, []string{"/bin/sh", "-c", installScript, "medai-component", id, mode, part})
	exec, err := cli.ExecCreate(ctx, container, opts)
	if err != nil {
		return 1
	}
	stream, err := cli.ExecAttach(ctx, exec.ID, client.ExecAttachOptions{})
	if err != nil {
		return 1
	}
	defer stream.Close()
	defer instances.TrackSSHHelper(exec.ID, false)()
	stop := context.AfterFunc(ctx, stream.Close)
	defer stop()
	drained := make(chan error, 1)
	go func() { _, err := stdcopy.StdCopy(io.Discard, io.Discard, stream.Reader); drained <- err }()
	if input != nil {
		if _, err = io.Copy(stream.Conn, input); err != nil {
			return 1
		}
	}
	_ = stream.CloseWrite()
	if err = <-drained; err != nil {
		return 1
	}
	return waitForExecExit(ctx, cli, exec.ID)
}

func prepareEditor(ctx context.Context, ch ssh.Channel, p *ssh.Permissions, id, mode string) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	cli, inst, user, err := authorizeExecution(ctx, p, true)
	if err != nil {
		return
	}
	status := componentExec(ctx, cli, *inst.ContainerId, user, id, mode, "probe", nil)
	cli.Close()
	if status == 0 {
		devcomponents.Default.Used(id, number(p, "userId"))
	}
	if status != 42 {
		return
	}
	fmt.Fprintln(ch.Stderr(), "MedAI: preparing VS Code components for this workspace...")
	err = devcomponents.Default.WithBundle(ctx, id, number(p, "userId"), func(files [2]string) error {
		// A cold download can outlive a grant, credential or container restart.
		cli, inst, user, err := authorizeExecution(ctx, p, true)
		if err != nil {
			return err
		}
		defer cli.Close()
		for i, part := range []string{"server", "cli"} {
			if part == "cli" && mode == "classic" {
				continue
			}
			file, err := os.Open(files[1-i])
			if err != nil {
				return err
			}
			code := componentExec(ctx, cli, *inst.ContainerId, user, id, mode, part, file)
			file.Close()
			if code != 0 {
				return fmt.Errorf("component installation failed")
			}
		}
		return nil
	})
	if err != nil {
		recordSSH(p, "editor.install", "failure", "component_unavailable")
		fmt.Fprintln(ch.Stderr(), "MedAI: offline components unavailable, continuing with Remote-SSH.")
	} else {
		recordSSH(p, "editor.install", "success", "")
	}
}
