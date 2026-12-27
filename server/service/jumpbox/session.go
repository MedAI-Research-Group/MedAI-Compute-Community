package jumpbox

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	instances "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
)

// HandleSession 处理SSH会话
func HandleSession(newChannel ssh.NewChannel, permissions *ssh.Permissions) {
	// 只接受session channel
	if newChannel.ChannelType() != "session" {
		newChannel.Reject(ssh.UnknownChannelType, "unknown channel type")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	_, err := AuthorizeSession(ctx, permissions)
	cancel()
	if err != nil {
		newChannel.Reject(ssh.Prohibited, "access denied")
		return
	}
	// Count an authenticated session before Accept acknowledges the channel.
	// Bootstrap execs can stay open with VS Code and are classified by Docker.
	closeActivity := sync.OnceFunc(instances.OpenActivitySession(number(permissions, targetInstanceIDKey)))
	defer closeActivity()
	channel, requests, err := newChannel.Accept()
	if err != nil {
		global.GVA_LOG.Error("接受SSH通道失败", zap.Error(err))
		return
	}
	defer channel.Close()

	// 处理通道请求
	var shellStarted bool
	shellChan := make(chan string, 1)
	sessionCtx, stop := context.WithCancel(context.Background())
	defer stop()
	windowSizeChan := make(chan struct{ width, height uint }, 10) // 缓冲窗口大小变化

	go func() {
		defer stop()
		defer close(shellChan)
		for req := range requests {
			switch req.Type {
			case "pty-req":
				// 接受PTY请求（必须在shell之前）
				req.Reply(true, nil)
			case "shell", "exec", "subsystem":
				var cmd struct{ Command string }
				valid := req.Type == "shell" && len(req.Payload) == 0
				if req.Type == "subsystem" && ssh.Unmarshal(req.Payload, &cmd) == nil && cmd.Command == "sftp" {
					valid = true
				}
				if req.Type == "exec" && ssh.Unmarshal(req.Payload, &cmd) == nil {
					switch cmd.Command {
					case "sh", "/bin/sh", "bash", "/bin/bash":
						valid = true
					}
				}
				if shellStarted || !valid {
					req.Reply(false, nil)
					continue
				}
				shellStarted = true
				req.Reply(true, nil)
				shellChan <- cmd.Command
			case "window-change":
				// 处理窗口大小变化，解析并传递
				// SSH window-change请求格式：4字节宽度(大端) + 4字节高度(大端)
				if len(req.Payload) >= 8 {
					width := uint(req.Payload[0])<<24 | uint(req.Payload[1])<<16 | uint(req.Payload[2])<<8 | uint(req.Payload[3])
					height := uint(req.Payload[4])<<24 | uint(req.Payload[5])<<16 | uint(req.Payload[6])<<8 | uint(req.Payload[7])
					select {
					case windowSizeChan <- struct{ width, height uint }{width, height}:
					default:
						// 如果通道满了，丢弃旧值
					}
				}
				req.Reply(true, nil)
			default:
				req.Reply(false, nil)
			}
		}
		close(windowSizeChan)
	}()

	// 等待shell请求，然后处理交互（阻塞直到完成）
	cmd, ok := <-shellChan
	if !ok {
		return
	}
	if cmd == "sftp" {
		handleSFTP(channel, permissions)
		return
	}
	if cmd != "" {
		closeActivity()
		runBootstrap(sessionCtx, channel, permissions, cmd)
		return
	}
	handleInteractiveSession(channel, permissions, windowSizeChan)
}

func handleInteractiveSession(channel ssh.Channel, permissions *ssh.Permissions, windowSizeChan <-chan struct{ width, height uint }) {
	ctx := context.Background()
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cli, inst, user, err := AuthorizeExecution(check, permissions)
	if err != nil {
		recordSSH(permissions, "ssh.shell", "denied", "execution_unavailable")
		channel.Write([]byte("实例访问已失效或隔离未就绪，请联系管理员\r\n"))
		return
	}
	defer cli.Close()

	// 创建exec实例，设置环境变量以支持vim等工具
	// 只设置TERM，不强制设置语言环境，避免容器中没有对应locale时出现警告
	execConfig := container.ExecOptions{
		User:         user,
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Tty:          true,
		Env: []string{
			"TERM=xterm-256color", // 只设置终端类型，支持256色和现代终端特性
		},
		// Docker can accept exec creation even when bash is missing. Select
		// the login shell inside the container using a fixed command.
		Cmd: []string{"/bin/sh", "-c", "if [ -x /bin/bash ]; then exec /bin/bash -l; else exec /bin/sh -l; fi"},
	}
	execResp, err := cli.ContainerExecCreate(check, *inst.ContainerId, execConfig)
	if err != nil {
		recordSSH(permissions, "ssh.shell", "failure", "execution_unavailable")
		channel.Write([]byte("无法创建实例终端\r\n"))
		return
	}

	// 附加到exec
	attachResp, err := cli.ContainerExecAttach(ctx, execResp.ID, container.ExecStartOptions{
		Tty: true,
	})
	if err != nil {
		recordSSH(permissions, "ssh.shell", "failure", "execution_unavailable")
		channel.Write([]byte("无法连接实例终端\r\n"))
		return
	}
	defer attachResp.Close()
	recordSSH(permissions, "ssh.shell", "success", "")

	// 处理窗口大小变化
	go func() {
		// A disconnected or revoked SSH channel closes the request stream.
		// Release the attach socket even if the shell is waiting for input.
		defer attachResp.Close()
		for size := range windowSizeChan {
			err := cli.ContainerExecResize(ctx, execResp.ID, container.ResizeOptions{
				Height: size.height,
				Width:  size.width,
			})
			if err != nil {
				global.GVA_LOG.Debug("调整容器终端大小失败", zap.Error(err))
			}
		}
	}()

	// A half-close on Docker's TTY socket can discard queued input and
	// output. Signal end-of-input to the terminal and keep reading until exit.
	go func() {
		if _, err := io.Copy(attachResp.Conn, channel); err == nil {
			_, _ = attachResp.Conn.Write([]byte{4})
		}
	}()
	if _, err := io.Copy(channel, attachResp.Reader); err != nil {
		return
	}
	// OpenSSH treats a channel closed without exit-status as a transport error.
	status := waitForExecExit(ctx, cli, execResp.ID)
	_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
}
