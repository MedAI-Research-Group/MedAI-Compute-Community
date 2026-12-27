package instance

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/flipped-aurora/gin-vue-admin/server/service/toolproxy"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
)

// Keep offline packages in the instance's writable layer. The Docker exec
// runs as the member, never as root. No host path comes from the instance.
const toolCache = `import os, sys
version = "%d%d" % sys.version_info[:2]
root = "/tmp/medai-webtools-v1-" + version
`

const toolEnvironment = toolCache + `
sys.path.insert(0, root)
os.environ["PYTHONPATH"] = os.pathsep.join(filter(None, [root, os.getenv("PYTHONPATH")]))
os.environ["JUPYTER_PATH"] = root + "/share/jupyter"
os.environ["JUPYTERLAB_DIR"] = root + "/share/jupyter/lab"
os.environ["JUPYTER_CONFIG_PATH"] = root + "/etc/jupyter"
os.environ["PYTHONDONTWRITEBYTECODE"] = "1"
`

const toolInstaller = toolCache + `
import shutil, tarfile, tempfile
if os.path.isdir(root):
    print("ok!", end="", flush=True)
else:
    print(version, end="", flush=True)
    tmp = tempfile.mkdtemp(dir="/tmp")
    try:
        with tarfile.open(fileobj=sys.stdin.buffer, mode="r|gz") as archive:
            archive.extractall(tmp, filter="data")
        while sys.stdin.buffer.read(65536):
            pass
        if not all(os.path.isdir(tmp + "/" + name) for name in ("jupyterlab", "ipykernel", "tensorboard")):
            sys.exit(1)
        try:
            os.rename(tmp, root)
        except OSError:
            if not os.path.isdir(root):
                raise
        print("ok!", end="", flush=True)
    finally:
        if os.path.isdir(tmp):
            shutil.rmtree(tmp)
`

func prepareTools(ctx context.Context, cli *engine.Client, t toolproxy.Target, dir string) error {
	failed := errors.New("工具依赖未就绪，请核对实例的 Python 3.11/3.12、系统盘空间和离线工具包")
	exec, err := cli.ExecCreate(ctx, t.Container, client.ExecCreateOptions{
		User: t.User, WorkingDir: "/tmp", AttachStdin: true, AttachStdout: true,
		Cmd: []string{"python3", "-I", "-c", toolInstaller},
	})
	if err != nil {
		return failed
	}
	stream, err := cli.ExecAttach(ctx, exec.ID, client.ExecAttachOptions{})
	if err != nil {
		return failed
	}
	defer stream.Close()
	stop := context.AfterFunc(ctx, stream.Close)
	defer stop()
	r, w := io.Pipe()
	defer r.Close()
	go func() {
		_, err := stdcopy.StdCopy(w, io.Discard, stream.Reader)
		w.CloseWithError(err)
	}()
	var code [3]byte
	if _, err := io.ReadFull(r, code[:]); err != nil {
		return failed
	}
	var archive string
	switch string(code[:]) {
	case "ok!":
		return nil
	case "311":
		archive = "311.tar.gz"
	case "312":
		archive = "312.tar.gz"
	default:
		return failed
	}
	file, err := os.Open(filepath.Join(dir, archive))
	if err != nil {
		return failed
	}
	defer file.Close()
	if _, err := io.Copy(stream.Conn, file); err != nil {
		return failed
	}
	stream.CloseWrite()
	if _, err := io.ReadFull(r, code[:]); err != nil || string(code[:]) != "ok!" {
		return failed
	}
	return nil
}
