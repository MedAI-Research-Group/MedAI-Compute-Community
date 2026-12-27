package instance

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/flipped-aurora/gin-vue-admin/server/service/toolproxy"
	"github.com/google/uuid"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
)

// The server is the exec PID itself. EOF on the private Docker stdin ends
// the service even if Compute exits. Never run a shell or parse user output.
//
//go:embed jupyterlab.py
var labProgram string

const toolRelay = `import os,socket,sys,threading
s=socket.create_connection(("127.0.0.1",int(sys.argv[1])),3)
s.settimeout(None)
def upload():
    try:
        while True:
            b=os.read(0,65536)
            if not b: break
            s.sendall(b)
    finally: s.shutdown(socket.SHUT_RDWR)
threading.Thread(target=upload,daemon=True).start()
while True:
    b=s.recv(65536)
    if not b: break
    sys.stdout.buffer.write(b)
    sys.stdout.buffer.flush()
`

type relayConn struct {
	net.Conn
	reader *io.PipeReader
}

func (c *relayConn) Read(b []byte) (int, error) { return c.reader.Read(b) }
func (c *relayConn) Close() error               { c.reader.Close(); return c.Conn.Close() }

func toolDial(cli *engine.Client, t toolproxy.Target, port int) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		info, err := cli.Inspect(ctx, t.Container)
		if err != nil || !runningTrainingContainer(info, t.Container) || info.State.StartedAt != t.Boot {
			return nil, errTool
		}
		exec, err := cli.ExecCreate(ctx, t.Container, client.ExecCreateOptions{User: t.User, AttachStdin: true, AttachStdout: true, Cmd: []string{"python3", "-I", "-c", toolRelay, strconv.Itoa(port)}})
		if err != nil {
			return nil, errTool
		}
		stream, err := cli.ExecAttach(ctx, exec.ID, client.ExecAttachOptions{})
		if err != nil {
			return nil, errTool
		}
		reader, writer := io.Pipe()
		finished := TrackSSHHelper(exec.ID, true)
		go func() {
			defer finished()
			_, err := stdcopy.StdCopy(writer, io.Discard, stream.Reader)
			writer.CloseWithError(err)
			stream.Close()
		}()
		return &relayConn{stream.Conn, reader}, nil
	}
}

var labProcesses sync.Map

type labProcess struct {
	idle     func(context.Context) bool
	activity toolproxy.Activity
}

//go:embed tensorboard.py
var tensorBoardProgram string

func launchTool(ctx context.Context, cli *engine.Client, t toolproxy.Target) (*toolproxy.Service, error) {
	failed := errors.New("JupyterLab 未就绪，请检查 Python 3、JupyterLab 4、可写目录和实例内端口 18888，修复后重试")
	port, program, endpoint := 18888, labProgram, "/api/status"
	board := t.Kind == "tensorboard"
	logs := ""
	if board {
		failed = errors.New("TensorBoard 未就绪，请检查 Python 3.11+、TensorBoard 2、目录权限与端口占用后重试")
		logs = "/tmp/medai-board-" + uuid.NewString()
		port, program, endpoint = 20000+rand.IntN(40000), tensorBoardProgram, "/data/logdir"
	}
	dial := toolDial(cli, t, port)
	if bundle := os.Getenv("MEDAI_TOOLS_BUNDLE_DIR"); bundle != "" {
		if err := prepareTools(ctx, cli, t, bundle); err != nil {
			return nil, err
		}
		program = toolEnvironment + "\n" + program
	}
	// Refuse occupied ports before launch. The Python process also disables
	// port retries, so a late conflict cannot silently change the destination.
	exec, err := cli.ExecCreate(ctx, t.Container, client.ExecCreateOptions{User: t.User, WorkingDir: t.Directory, AttachStdin: true, AttachStdout: true, Cmd: []string{"python3", "-P", "-c", program, t.Directory, strconv.Itoa(port), strconv.FormatUint(t.Inode, 10), logs}})
	if err != nil {
		return nil, failed
	}
	stream, err := cli.ExecAttach(ctx, exec.ID, client.ExecAttachOptions{})
	if err != nil {
		return nil, failed
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer labProcesses.Delete(exec.ID)
		defer stream.Close()
		stdcopy.StdCopy(io.Discard, io.Discard, stream.Reader)
	}()
	var once sync.Once
	stop := func(ctx context.Context) error {
		once.Do(func() { stream.CloseWrite() })
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return errors.New("停止尚未确认，请刷新后重试")
		}
	}
	probe := &http.Client{Transport: &http.Transport{DialContext: dial, DisableKeepAlives: true}, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	status := func(ctx context.Context) (int, bool) {
		state, err := cli.ExecInspect(ctx, exec.ID, client.ExecInspectOptions{})
		if err != nil || !state.Running || state.ContainerID != t.Container || state.PID <= 0 {
			return 0, false
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://127.0.0.1:"+strconv.Itoa(port)+endpoint, nil)
		resp, err := probe.Do(req)
		if err != nil {
			return 0, false
		}
		defer resp.Body.Close()
		if board {
			var data struct{ Logdir string }
			ok := resp.StatusCode == 200 && json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&data) == nil && data.Logdir == logs
			return 0, ok
		}
		var data struct {
			Kernels *int `json:"kernels"`
		}
		if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&data) != nil || data.Kernels == nil {
			return 0, false
		}
		return *data.Kernels, true
	}
	ready := func(ctx context.Context) bool { _, ok := status(ctx); return ok }
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-done:
			if board {
				if state, err := cli.ExecInspect(ctx, exec.ID, client.ExecInspectOptions{}); err == nil {
					switch state.ExitCode {
					case 41:
						return nil, errors.New("缺少 TensorBoard，请在实例中运行 python3 -m pip install --user 'tensorboard>=2.16,<3' 后重试")
					case 42:
						return nil, errors.New("事件为空，请选择直接含 events.out.tfevents.* 的目录，等待写入指标后重试")
					case 43:
						return nil, errors.New("事件日志损坏或尚未写完，请等待写入完成或恢复有效文件后重试")
					case 44:
						return nil, errors.New("请使用真实事件目录，移除链接并限制为 256 个以内的普通事件文件")
					}
				}
			}
			return nil, failed
		case <-ctx.Done():
			stop(ctx)
			return nil, failed
		case <-tick.C:
			if !ready(ctx) {
				continue
			}
			proc := &labProcess{idle: func(ctx context.Context) bool { n, ok := status(ctx); return ok && n == 0 }}
			labProcesses.Store(exec.ID, proc)
			proxy := toolproxy.Proxy(port, dial)
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" && r.Method != "HEAD" {
					defer openSession(t.Instance, false)()
				}
				proxy.ServeHTTP(w, r)
			})
			return &toolproxy.Service{Handler: proc.activity.Track(handler), Ready: ready, Stop: stop, Done: done}, nil
		}
	}
}
