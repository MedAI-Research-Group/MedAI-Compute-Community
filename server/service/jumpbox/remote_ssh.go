package jumpbox

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/flipped-aurora/gin-vue-admin/server/service/devcomponents"
	instances "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
	"golang.org/x/crypto/ssh"
)

// Remote SSH streams its installer on stdin. Keep the Docker stream binary
// (no PTY), with stderr separate from the client's bootstrap protocol.
func runBootstrap(ctx context.Context, ch ssh.Channel, p *ssh.Permissions, shell string) {
	status := uint32(1)
	defer func() {
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
	}()
	var input io.Reader = ch
	if p.Extensions["project"] != "" && devcomponents.Default.Enabled() {
		replay, id, mode := installerInput(ch, time.Second)
		defer replay.Close()
		input = replay
		if id != "" {
			prepareEditor(ctx, ch, p, id, mode)
		}
	}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cli, inst, user, err := authorizeExecution(check, p, true)
	if err != nil || user == "" {
		if cli != nil {
			cli.Close()
		}
		recordSSH(p, "ssh.exec", "denied", "execution_unavailable")
		fmt.Fprintln(ch.Stderr(), "请确认实例正在运行、身份和密码有效，并联系管理员检查隔离和磁盘额度")
		return
	}
	defer cli.Close()
	exec, err := cli.ExecCreate(check, *inst.ContainerId, remoteOptions(user, []string{shell}))
	if err != nil {
		recordSSH(p, "ssh.exec", "failure", "execution_unavailable")
		return
	}
	stream, err := cli.ExecAttach(check, exec.ID, client.ExecAttachOptions{})
	if err != nil {
		recordSSH(p, "ssh.exec", "failure", "attachment_failed")
		return
	}
	defer stream.Close()
	defer instances.TrackSSHHelper(exec.ID, false)()
	stop := context.AfterFunc(ctx, stream.Close)
	defer stop()
	go func() {
		_, _ = io.Copy(stream.Conn, input)
		_ = stream.CloseWrite()
	}()
	_, err = stdcopy.StdCopy(ch, ch.Stderr(), stream.Reader)
	if err == nil {
		status = waitForExecExit(ctx, cli, exec.ID)
	}
	if status == 0 {
		recordSSH(p, "ssh.exec", "success", "")
	} else {
		recordSSH(p, "ssh.exec", "failure", "command_failed")
	}
}

// Docker can close the output stream before recording the process exit.
// Send a failure status if Docker never confirms how the process finished.
func waitForExecExit(ctx context.Context, cli *engine.Client, id string) uint32 {
	inspect, done := context.WithTimeout(ctx, 5*time.Second)
	defer done()
	for inspect.Err() == nil {
		state, err := cli.ExecInspect(inspect, id, client.ExecInspectOptions{})
		if err != nil {
			break
		}
		if !state.Running && state.ExitCode >= 0 {
			return uint32(state.ExitCode)
		}
		time.Sleep(25 * time.Millisecond)
	}
	return 1
}

func remoteOptions(user string, cmd []string) client.ExecCreateOptions {
	return client.ExecCreateOptions{
		User: user, WorkingDir: "/data", Env: []string{"HOME=/data"},
		AttachStdin: true, AttachStdout: true, AttachStderr: true, Cmd: cmd,
	}
}
