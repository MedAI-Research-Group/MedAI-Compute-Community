package integration

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// Runs only in the disposable supported-quota Docker lifecycle.
func (f fileFixture) checkEnvironmentSnapshot(t *testing.T, admin, token, other string, id uint, name, password string, imageID, nodeID uint) {
	dockerOutput(t, "exec", name, "sh", "-ec", `cd /tmp
python3 - <<'PY'
import zipfile
with zipfile.ZipFile('probe-1.0-py3-none-any.whl','w') as w:
    w.writestr('probe.py', 'answer=42')
    w.writestr('probe-1.0.dist-info/METADATA','Metadata-Version: 2.1\nName: probe\nVersion: 1.0\n')
    w.writestr('probe-1.0.dist-info/WHEEL','Wheel-Version: 1.0\nRoot-Is-Purelib: true\nTag: py3-none-any\n')
    w.writestr('probe-1.0.dist-info/RECORD','')
PY
python3 -m pip install --no-cache-dir --no-index --target=/tmp/lib ./probe-1.0-py3-none-any.whl
rm probe*.whl
mkdir .ssh; echo secret >.ssh/id_rsa
echo retained-secret >/data/private-result
dd if=/dev/zero of=/tmp/padding bs=1M count=8
python3 -c 'import os; f=open("/data/fill","wb"); os.posix_fallocate(f.fileno(),0,1020<<20)'`)
	const snapshots = "/instance/snapshots"
	target := fmt.Sprintf("?ID=%d", id)
	audit := func(request, action string) {
		var events struct {
			List []struct {
				Action, Result string
				InstanceID     uint
			}
		}
		r := f.call("GET", "/hostSystem/audit?action="+action+"&requestId="+request, admin, "", nil, nil)
		expectFileResponse(t, r, 0, &events)
		if len(events.List) != 1 || events.List[0].Result != "success" || events.List[0].InstanceID == 0 || strings.Contains(r.Body.String(), password) || strings.Contains(r.Body.String(), "probe") {
			t.Fatalf("bad audit %s", action)
		}
	}
	full := f.call("POST", snapshots+target, token, "", nil, nil)
	var denial struct {
		List []struct{ Reason, Result string }
	}
	expectFileResponse(t, f.call("GET", "/hostSystem/audit?action=snapshot.save&requestId="+full.Header().Get("X-Request-ID"), admin, "", nil, nil), 0, &denial)
	if len(denial.List) != 1 || denial.List[0].Result != "denied" {
		t.Fatal(denial)
	}
	// XFS may return ENOSPC for a project limit. Check that the response
	// matches the actual kernel error recorded in the audit event.
	message := map[string]string{"quota_exceeded": "硬配额", "storage_full": "存储空间不足"}[denial.List[0].Reason]
	if msg := expectFileResponse(t, full, 7, nil); message == "" || !strings.Contains(msg, message) {
		t.Fatalf("snapshot storage denial mismatch: %s", denial.List[0].Reason)
	}
	var list []any
	expectFileResponse(t, f.call("GET", snapshots, token, "", nil, nil), 0, &list)
	if len(list) != 0 {
		t.Fatal("partial snapshot published")
	}
	r := f.call("POST", "/instance/dependencies"+target, token, "", nil, nil)
	var requirements string
	expectFileResponse(t, r, 0, &requirements)
	if !strings.Contains(requirements, "probe==1.0") || strings.Contains(requirements, password) {
		t.Fatal("invalid dependency export")
	}
	audit(r.Header().Get("X-Request-ID"), "dependencies.export")
	const inventory = "/instance/environmentInventory"
	expectFileResponse(t, f.call("GET", inventory+target, other, "", nil, nil), 7, nil)
	// This fixture mounts the member's private dataset.
	expectFileResponse(t, f.call("GET", inventory+target, admin, "", nil, nil), 7, nil)
	var detail struct {
		Digest   string
		Packages []struct{ Name, Version, Source string }
	}
	read := f.call("GET", inventory+target, token, "", nil, nil)
	expectFileResponse(t, read, 0, &detail)
	found := false
	for _, p := range detail.Packages {
		if p.Name == "probe" && p.Version == "1.0" && p.Source == "layer" {
			found = true
		}
	}
	if !found || detail.Digest == "" || strings.Contains(read.Body.String(), "retained-secret") || read.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("invalid environment inventory")
	}
	audit(read.Header().Get("X-Request-ID"), "environment.inspect")
	var catalog struct {
		Instances []struct {
			ID     uint
			Digest string
		}
	}
	expectFileResponse(t, f.call("GET", inventory, token, "", nil, nil), 0, &catalog)
	found = false
	for _, item := range catalog.Instances {
		if item.ID == id && item.Digest == detail.Digest {
			found = true
		}
	}
	if !found {
		t.Fatal("current instance missing from environment catalog")
	}
	dockerOutput(t, "exec", name, "sh", "-ec", "grep retained-secret /data/private-result; rm /data/fill")
	usage := func() uint64 {
		var report struct {
			Accounts []struct {
				Workspace struct {
					Enforced  bool
					UsedBytes uint64
				}
			}
		}
		expectFileResponse(t, f.call("GET", "/instance/storageQuota", token, "", nil, nil), 0, &report)
		if len(report.Accounts) != 1 || !report.Accounts[0].Workspace.Enforced {
			t.Fatal("missing enforced quota")
		}
		return report.Accounts[0].Workspace.UsedBytes
	}
	expectFileResponse(t, f.call("POST", "/instance/stopInstance"+target, token, "", nil, nil), 0, nil)
	before := usage()
	r = f.call("POST", snapshots+target, token, "", nil, nil)
	var saved struct {
		ID, Digest, Source string
		Bytes              int64
	}
	expectFileResponse(t, r, 0, &saved)
	if saved.ID == "" || saved.Bytes < 8<<20 || saved.Digest == "" || strings.Contains(r.Body.String(), password) {
		t.Fatal("invalid snapshot")
	}
	audit(r.Header().Get("X-Request-ID"), "snapshot.save")
	if usage() < before+8<<20 {
		t.Fatal("snapshot not counted")
	}
	paths, err := filepath.Glob(filepath.Join(os.Getenv("EVAL_WORKSPACE_ROOT"), ".snapshots-*", saved.ID, "layer.tar"))
	if err != nil || len(paths) != 1 {
		t.Fatal("missing published archive")
	}
	archive, err := os.ReadFile(paths[0])
	for _, excluded := range []string{password, "retained-secret", ".ssh/id_rsa", "datasets/private/samples", "usr/sbin/docker-init"} {
		if err != nil || bytes.Contains(archive, []byte(excluded)) {
			t.Fatal("archive missing or contains credentials, mounts or runtime files")
		}
	}
	// Simulate loss of the service after writing the layer but before publication.
	pending, err := os.MkdirTemp(filepath.Dir(filepath.Dir(paths[0])), ".pending-")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(pending, "layer.tar"), archive, 0600); err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.call("GET", snapshots, token, "", nil, nil), 0, &list)
	if _, err = os.Stat(pending); !os.IsNotExist(err) || len(list) != 1 {
		t.Fatal("interrupted staging not reclaimed")
	}
	for _, actor := range []string{other, admin} {
		expectFileResponse(t, f.call("GET", snapshots, actor, "", nil, nil), 0, &list)
		if len(list) != 0 {
			t.Fatal("snapshot disclosed")
		}
		expectFileResponse(t, f.call("DELETE", snapshots+"?snapshotId="+saved.ID, actor, "", nil, nil), 7, nil)
	}
	body := map[string]any{"name": "restore-" + uuid.NewString()[:8], "imageId": imageID, "nodeId": nodeID, "creationRequestId": uuid.NewString(), "snapshotId": saved.ID, "specMode": "custom", "customCpuCores": 1, "customMemoryGb": 1, "customSystemDiskGb": 1}
	const create = "/instance/createInstance"
	expectFileResponse(t, f.json("POST", create, other, body), 7, nil)
	expectFileResponse(t, f.json("POST", create, token, body), 7, nil)
	expectFileResponse(t, f.call("DELETE", "/instance/deleteInstance"+target, token, "", nil, nil), 0, nil)
	var original uint
	for _, dir := range f.workDirectories(t, token).Directories {
		if dir.Name == saved.Source && dir.IdleSince != nil {
			original = dir.ID
		}
	}
	if original == 0 {
		t.Fatal("source directory not retained")
	}
	body["workDirectoryId"] = uint(99999999)
	expectFileResponse(t, f.json("POST", create, token, body), 7, nil)
	delete(body, "workDirectoryId")
	body["mountedDatasets"] = []string{"private:missing-snapshot-dataset"}
	expectFileResponse(t, f.json("POST", create, token, body), 7, nil)
	delete(body, "mountedDatasets")
	r = f.json("POST", create, token, body)
	var restored struct {
		ID                                uint
		ContainerName, InitialSshPassword string
	}
	expectFileResponse(t, r, 0, &restored)
	n := restored.ContainerName
	t.Cleanup(func() {
		if exec.Command("docker", "inspect", n).Run() == nil {
			dockerOutput(t, "rm", "-f", n)
		}
	})
	if restored.ID == id || restored.InitialSshPassword == password || restored.InitialSshPassword == "" {
		t.Fatal("reused instance identity or credential")
	}
	audit(r.Header().Get("X-Request-ID"), "snapshot.restore")
	var result struct{ Content string }
	expectFileResponse(t, f.call("GET", workDirectoryFile(original, "content", "private-result"), token, "", nil, nil), 0, &result)
	if strings.TrimSpace(result.Content) != "retained-secret" {
		t.Fatal("restore changed the retained workspace")
	}
	dockerOutput(t, "exec", n, "sh", "-ec", `test ! -e /data/private-result; test ! -e /datasets/private/samples; test ! -e /tmp/.ssh/id_rsa; test -w /tmp/lib/probe.py; PYTHONPATH=/tmp/lib python3 -c 'import probe; assert probe.answer==42'`)
	expectFileResponse(t, f.json("POST", create, token, body), 7, nil)
	expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", restored.ID), token, "", nil, nil), 0, nil)
	expectFileResponse(t, f.call("DELETE", snapshots+"?snapshotId="+saved.ID, token, "", nil, nil), 0, nil)
}
