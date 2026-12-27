package integration

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
)

func (f fileFixture) testPersonalWorkspaceRejectsChangedOwnership(t *testing.T) {
	f.dir = filepath.Join(t.TempDir(), "medai-tianqi-owner-conflict")
	t.Setenv("EVAL_WORKSPACE_ROOT", filepath.Dir(f.dir))
	if err := os.Mkdir(f.dir, 0700); err != nil {
		t.Fatal(err)
	}
	var owner system.SysUser
	if err := f.db.First(&owner).Error; err != nil {
		t.Fatal(err)
	}
	identity := instance.RuntimeIdentity{OwnerID: owner.ID, AccountUUID: owner.UUID.String(), UnixID: 1000001}
	dir := instance.WorkDirectory{Name: "personal", Path: f.dir, OwnerID: &owner.ID, RuntimeID: &identity.UnixID}
	if err := f.db.FirstOrCreate(&identity).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Create(&dir).Error; err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.json("POST", workDirectoryFile(dir.ID, "create", ""), f.admin, map[string]string{"path": "unsafe"}), 7, nil)
	if _, err := os.Stat(filepath.Join(f.dir, "unsafe")); !os.IsNotExist(err) {
		t.Fatalf("write to mismatched workspace: %v", err)
	}
	var job instance.WorkDirectoryCopy
	expectFileResponse(t, f.json("POST", workDirectoryRoute+"/copy", f.admin, map[string]any{"id": dir.ID, "name": "unverified-copy"}), 0, &job)
	f.waitWorkDirectoryCopy(t, job.ID, instance.WorkCopyFailed)
}

func containerIdentity(t *testing.T, name string) string {
	t.Helper()
	identity := strings.TrimSpace(dockerOutput(t, "exec", name, "sh", "-ec", `test "$(id -u)" != 0
test "$(id -u)" = "$(id -g)"
test "$HOME" = /data
grep -q '^NoNewPrivs:[[:space:]]*1' /proc/self/status
grep -q '^CapEff:[[:space:]]*0000000000000000' /proc/self/status
printf '%s:%s' "$(id -u)" "$(id -g)"`))
	if identity == fmt.Sprintf("%d:%d", os.Geteuid(), os.Getegid()) {
		t.Fatal("shared service identity")
	}
	return identity
}

func (f fileFixture) checkPersonalFiles(t *testing.T, id uint, name, identity, otherID, other string) {
	t.Helper()
	f.id = id
	expectFileResponse(t, f.change("POST", "mkdir", map[string]string{"path": "web"}), 0, nil)
	expectFileResponse(t, f.change("POST", "create", map[string]string{"path": "web/code.py"}), 0, nil)
	expectFileResponse(t, f.change("PUT", "content", map[string]string{"path": "web/code.py", "content": "print(42)"}), 0, nil)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "input.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("input")); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	// Even an administrator needs approval. The project-quota fixture covers
	// approved uploads. Here the editor creates the file for the ownership check.
	upload := f.call("POST", f.query("upload", "web"), f.admin, form.FormDataContentType(), &body, nil)
	if msg := expectFileResponse(t, upload, 7, nil); !strings.Contains(msg, "传输中心") {
		t.Fatalf("expected upload approval guidance, got %q", msg)
	}
	expectFileResponse(t, f.change("POST", "create", map[string]string{"path": "web/input.txt"}), 0, nil)
	expectFileResponse(t, f.change("PUT", "content", map[string]string{"path": "web/input.txt", "content": "input"}), 0, nil)
	expectFileResponse(t, f.call("GET", f.query("content", "web/input.txt"), other, "", nil, nil), 7, nil)
	dockerOutput(t, "exec", name, "sh", "-ec", `cd /data; echo result > web/result
for file in . web web/code.py web/input.txt web/result; do test "$(stat -c %u:%g "$file")" = "$1"; done
echo more >> web/input.txt`, "sh", identity)
	dockerOutput(t, "exec", "--workdir", "/", "--user", otherID, name, "sh", "-ec", "test ! -r /data/web/input.txt && test ! -w /data")
}

func checkPython(t *testing.T, name string) {
	if exec.Command("docker", "exec", name, "python3", "-V").Run() != nil {
		t.Skip("requires a Python image with venv and pip")
	}
	dockerOutput(t, "exec", name, "sh", "-ec", `cd /data
python3 -m venv .venv
.venv/bin/python - <<'PY'
from pathlib import Path
import zipfile
cache = Path.home()/'.cache'
cache.mkdir(exist_ok=True)
(cache/'marker').write_text('ok')
with zipfile.ZipFile('probe-1.0-py3-none-any.whl','w') as w:
    w.writestr('probe.py', 'answer=42')
    w.writestr('probe-1.0.dist-info/METADATA','Metadata-Version: 2.1\nName: probe\nVersion: 1.0\n')
    w.writestr('probe-1.0.dist-info/WHEEL','Wheel-Version: 1.0\nRoot-Is-Purelib: true\nTag: py3-none-any\n')
    w.writestr('probe-1.0.dist-info/RECORD','')
PY
.venv/bin/python -m pip install --no-index ./probe-1.0-py3-none-any.whl
echo 'import probe; assert probe.answer == 42' > check.py
.venv/bin/python check.py`)
}
