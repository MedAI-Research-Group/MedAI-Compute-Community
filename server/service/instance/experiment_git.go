package instance

import (
	"context"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
)

var gitEvidence = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64}) ([01?])$`)

// Never invoke Git on the host. Only the commit and dirty flag cross the
// container boundary. A member controls this checkout, so this is provenance,
// not proof of code integrity. A missing binary/repository is non-fatal.
const gitProbe = `
import os, subprocess as sp, sys
sys.tracebacklimit = 0
os.chdir(sys.argv[1])
if os.getcwd() != sys.argv[1]:
    sys.exit(1)
git = ["git", "--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"]
opts = dict(stdin=sp.DEVNULL, stderr=sp.DEVNULL, stdout=sp.PIPE,
            env={"PATH": "/usr/bin:/bin:/usr/local/bin", "GIT_CONFIG_NOSYSTEM":"1",
                 "GIT_CONFIG_GLOBAL":"/dev/null", "GIT_TERMINAL_PROMPT":"0"})
sha = sp.run(git+["rev-parse","--verify","HEAD"], timeout=.4, check=True, **opts).stdout.strip()
dirty = "?"
with sp.Popen(git+["status","--porcelain","--ignore-submodules=all","--", ".", ":(exclude)medai-*.log", ":(exclude)medai-*.start", ":(exclude)medai-*.cancel"], **opts) as p:
    import select
    try:
        if select.select([p.stdout], [], [], .6)[0]:
            if p.stdout.read(1):
                dirty = "1"
            elif p.wait(timeout=.1) == 0:
                dirty = "0"
    finally:
        if p.poll() is None:
            p.kill()
print(sha.decode("ascii"), dirty)
`

func probeProjectGit(ctx context.Context, cli *client.Client, id, user, project string) (string, *bool) {
	if project == "" {
		project = "/data"
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 3*time.Second {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	exec, err := cli.ContainerExecCreate(ctx, id, container.ExecOptions{
		User: user, WorkingDir: "/data", AttachStdout: true, Tty: true,
		Cmd: []string{"python3", "-I", "-S", "-c", gitProbe, project},
	})
	if err != nil || exec.ID == "" {
		return "", nil
	}
	stream, err := cli.ContainerExecAttach(ctx, exec.ID, container.ExecStartOptions{Tty: true})
	if err != nil {
		return "", nil
	}
	defer stream.Close()
	deadline, _ := ctx.Deadline()
	if stream.Conn.SetReadDeadline(deadline) != nil {
		return "", nil
	}
	raw, err := io.ReadAll(io.LimitReader(stream.Reader, 80))
	if err != nil || len(raw) >= 80 {
		return "", nil
	}
	matches := gitEvidence.FindStringSubmatch(strings.TrimSpace(string(raw)))
	if matches == nil {
		return "", nil
	}
	if matches[2] == "?" {
		return matches[1], nil
	}
	dirty := matches[2] == "1"
	return matches[1], &dirty
}
