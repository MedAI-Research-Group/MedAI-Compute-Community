package integration

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/datasetlibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

// Project IDs are filesystem-wide. Verify the runner's loop image before setting limits.
func TestPrivateTransferJointMounts(t *testing.T) {
	root := os.Getenv("MEDAI_TEST_PROJECT_ROOT")
	if root == "" || os.Getenv("MEDAI_TEST_SYSTEM_DISK") != "supported" {
		t.Skip("requires disposable project quotas")
	}
	sandbox, err := os.Getwd()
	tag := os.Getenv("MEDAI_TEST_SSH_DOCKER_IMAGE")
	if err != nil || filepath.Dir(sandbox) != "/tmp" || !strings.HasPrefix(sandbox, "/tmp/medai-docker.") ||
		root != filepath.Join(sandbox, "data/medai-quota-test") || os.Getenv("MEDAI_TEST_ISOLATED_NETWORK") != "1" ||
		os.Getenv("DOCKER_HOST") != "unix:///var/run/docker.sock" || tag == "" || os.Getenv("MEDAI_SYSTEM_DISK_PROBE_IMAGE") == "" {
		t.Fatal("requires isolated Docker storage runner")
	}
	var st unix.Stat_t
	if resolved, err := filepath.EvalSymlinks(root); err != nil || resolved != root || unix.Stat(root, &st) != nil {
		t.Fatal("invalid quota root")
	}
	backing, err := os.ReadFile(fmt.Sprintf("/sys/dev/block/%d:%d/loop/backing_file", unix.Major(st.Dev), unix.Minor(st.Dev)))
	dockerRoot, infoErr := exec.Command("docker", "info", "--format", "{{.DockerRootDir}}").Output()
	if err != nil || strings.TrimSpace(string(backing)) != filepath.Join(sandbox, "test.xfs") ||
		infoErr != nil || strings.TrimSpace(string(dockerRoot)) != filepath.Dir(root) {
		t.Fatal("expected disposable loop image and Docker daemon")
	}

	f := newFileFixture(t)
	for _, key := range []string{"EVAL_DATASETS_ROOT", "EVAL_WORKSPACE_ROOT"} {
		dir, err := os.MkdirTemp(root, "joint-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.RemoveAll(dir); err != nil {
				t.Error(err)
			}
		})
		t.Setenv(key, dir)
	}
	t.Setenv("MEDAI_PROJECT_QUOTA", "1")
	login := f.memberLogin(t)
	owner, member := login(1)
	other, outsider := login(2)
	_, admin := f.tokenFor(t, system.MedAIAdminAuthority)
	for _, kind := range []string{"private", "workspace"} {
		expectFileResponse(t, f.json("PUT", "/instance/storageQuota", admin, map[string]any{"kind": kind, "ownerId": owner, "limitGiB": 1}), 0, nil)
	}
	scope, err := filemanager.OpenWorkspace(os.Getenv("EVAL_DATASETS_ROOT"))
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	private := 2000000 + uint32(owner)
	// Earlier fixtures use the same project ID on this disposable filesystem.
	waitProjectUsage(t, scope, private, 0)
	used := func() uint64 {
		t.Helper()
		limit, n, err := scope.ProjectQuota(private, 0)
		if err != nil || limit != 1 {
			t.Fatalf("private quota: limit=%d err=%v", limit, err)
		}
		return n
	}
	upload := func(kind, path string) string {
		data := bytes.Repeat([]byte(kind+"-v1:"), 1<<16)
		digest := fmt.Sprintf("%x", sha256.Sum256(data))
		before := used()
		job := f.transferAction(t, member, transfer.Request{
			Action: "submit", Kind: kind, Visibility: "private", Source: "local", Confirmed: true,
			Reason: "training", Name: "Synthetic", Version: "v1", Folder: kind == "model",
			Files: []transfer.File{{Path: path, Size: int64(len(data)), SHA256: digest}},
		})
		if job.State != "pending" {
			t.Fatalf("%s submit: %s", kind, job.State)
		}
		action := func(token, op, want string) transfer.Job {
			t.Helper()
			j := f.transferAction(t, token, transfer.Request{ID: job.ID, Action: op})
			if j.State != want {
				t.Fatalf("%s %s: %s", kind, op, j.State)
			}
			return j
		}
		chunk := func(token string, start, end, code int) {
			t.Helper()
			url := fmt.Sprintf("%s?id=%d&file=0&offset=%d", transferRoute, job.ID, start)
			expectFileResponse(t, f.call("PUT", url, token, "application/octet-stream", bytes.NewReader(data[start:end]), nil), code, nil)
		}
		half := len(data) / 2
		chunk(member, 0, half, 7)
		action(admin, "approve", "waiting")
		action(member, "start", "running")
		chunk(outsider, 0, half, 7)
		chunk(member, 0, half, 0)
		if used() < before+uint64(half) {
			t.Fatalf("%s missing staged charge", kind)
		}
		chunk(member, half, len(data), 0)
		done := action(member, "finish", "done")
		// XFS can still charge the unlinked verification receipt. Compare
		// against both live libraries before testing idempotent delivery.
		collection, err := instance.TransferTarget(t.Context(), "private", owner, 0)
		if err != nil {
			t.Fatal(err)
		}
		live, err := collection.Usage(t.Context())
		collection.Close()
		if err != nil {
			t.Fatal(err)
		}
		waitProjectUsage(t, scope, private, live.DiskBytes)
		after := used()
		if after != live.DiskBytes || after < before+uint64(len(data)) {
			t.Fatalf("%s accounting mismatch: before=%d after=%d live=%d", kind, before, after, live.DiskBytes)
		}
		if done.Result == "" || action(member, "finish", "done").Result != done.Result || used() != after {
			t.Fatalf("%s duplicate delivery changed the result or quota", kind)
		}
		return digest
	}
	datasetHash := upload("dataset", "cases.bin")
	modelHash := upload("model", "nested/weights.ckpt")
	catalog := func(token string) (datasetlibrary.Library, []modellibrary.Model) {
		t.Helper()
		var d datasetlibrary.Library
		var m []modellibrary.Model
		expectFileResponse(t, f.call("GET", "/instance/datasetLibrary?visibility=private", token, "", nil, nil), 0, &d)
		expectFileResponse(t, f.call("GET", "/models", token, "", nil, nil), 0, &m)
		return d, m
	}
	d, m := catalog(member)
	if len(d.Datasets) != 1 || len(d.Datasets[0].Versions) != 1 || len(m) != 1 || len(m[0].Versions) != 1 || d.Quota.Reserved != 0 {
		t.Fatal("expected one delivered version per library and no outstanding reservation")
	}
	if od, om := catalog(outsider); len(od.Datasets) != 0 || len(om) != 0 {
		t.Fatal("private catalog leaked")
	}
	refs := []string{fmt.Sprintf("private:@v/%d", d.Datasets[0].Versions[0].ID)}
	ids := []uint{m[0].Versions[0].ID}
	if _, err := modellibrary.ResolveMounts(f.db, other, ids); err == nil {
		t.Fatal("foreign model resolved")
	}
	if filemanager.WithDatasetDirectories(other, false, refs, func([]model.DatasetMount) error { return nil }) == nil {
		t.Fatal("foreign dataset resolved")
	}

	// Provision through the production API so both read-only flags come from the platform.
	node := computenode.ComputeNode{Name: ptr("isolated"), DockerAddress: ptr("unix:///var/run/docker.sock"), UseTls: ptr(false), IsOnShelf: ptr(true), Cpu: ptr(int64(4)), Memory: ptr(int64(4)), SystemDisk: ptr(int64(3))}
	image := imageregistry.ImageRegistry{Name: ptr("isolated"), Address: &tag, IsOnShelf: ptr(true)}
	for _, row := range []any{&node, &image} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	limit := map[string]int{"instances": 1, "running": 1, "cpu": 1, "memoryGiB": 1, "gpu": 0}
	expectFileResponse(t, f.json("PUT", quotaURL, admin, map[string]any{"ownerId": owner, "limit": limit}), 0, nil)
	expectFileResponse(t, f.json("PUT", "/instance/systemDisk", admin, map[string]any{"ownerId": owner, "limitGiB": 1}), 0, nil)
	body := map[string]any{
		"name": "joint-" + uuid.NewString()[:12], "creationRequestId": uuid.NewString(), "imageId": image.ID, "nodeId": node.ID,
		"specMode": "custom", "customCpuCores": 1, "customMemoryGb": 1, "customSystemDiskGb": 1,
		"mountedDatasets": refs, "modelVersionIds": ids,
	}
	var created struct {
		ID            uint
		ContainerName string
	}
	expectFileResponse(t, f.json("POST", "/instance/createInstance", member, body), 0, &created)
	if created.ID == 0 || created.ContainerName == "" {
		t.Fatal("missing joint instance")
	}
	t.Cleanup(func() {
		if exec.Command("docker", "inspect", created.ContainerName).Run() == nil {
			dockerOutput(t, "rm", "-f", created.ContainerName)
		}
	})
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/findInstance?ID=%d", created.ID), outsider, "", nil, nil), 7, nil)
	datasetDir := fmt.Sprintf("/datasets/private/%d/v1", d.Datasets[0].ID)
	modelDir := fmt.Sprintf("/models/private/%d/%d", m[0].ID, ids[0])
	raw, err := exec.Command("docker", "inspect", "--format", "{{json .Mounts}}", created.ContainerName).Output()
	var mounts []struct {
		Destination string
		RW          bool
	}
	if err != nil || json.Unmarshal(raw, &mounts) != nil {
		t.Fatal("could not inspect instance mounts", err)
	}
	for _, dir := range []string{datasetDir, modelDir} {
		found := false
		for _, mount := range mounts {
			if mount.Destination == dir {
				if mount.RW {
					t.Fatal("writable mount", dir)
				}
				found = true
			}
		}
		if !found {
			t.Fatal("missing mount", dir)
		}
	}
	dockerOutput(t, "exec", created.ContainerName, "python3", "-c", `
import errno, hashlib, pathlib, sys
for name, digest in zip(sys.argv[1::2], sys.argv[2::2]):
    path = pathlib.Path(name)
    if hashlib.sha256(path.read_bytes()).hexdigest() != digest:
        raise RuntimeError("wrong delivered content: " + name)
    try:
        with path.open("ab"):
            pass
    except OSError as exc:
        if exc.errno not in (errno.EROFS, errno.EACCES):
            raise
    else:
        raise RuntimeError("writable resource: " + name)
`, datasetDir+"/cases.bin", datasetHash, modelDir+"/nested/weights.ckpt", modelHash)
	expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", created.ID), member, "", nil, nil), 0, nil)
}
