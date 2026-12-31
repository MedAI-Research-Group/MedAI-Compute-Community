package integration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	t.Run("append to mounted dataset and model", func(t *testing.T) {
		started := dockerOutput(t, "inspect", "--format", "{{.State.StartedAt}}", created.ContainerName)
		ctx, cancel := context.WithCancel(t.Context())
		stopped := make(chan struct{})
		go func() { defer close(stopped); transfer.Run(ctx) }()
		defer func() { cancel(); <-stopped }()
		body := []byte("new annotation")
		for _, item := range []struct {
			kind, original string
			resource, base uint
		}{
			{"dataset", "cases.bin", d.Datasets[0].ID, d.Datasets[0].Versions[0].ID},
			{"model", "nested/weights.ckpt", m[0].ID, m[0].Versions[0].ID},
		} {
			r := transfer.Request{Action: "submit", Source: "local", Kind: item.kind, Visibility: "private", Name: "Synthetic", Reason: "append", Confirmed: true,
				Version: "v2", ResourceID: fmt.Sprint(item.resource), BaseVersionID: item.base,
				Files: []transfer.File{{Path: item.original, Size: int64(len(body)), SHA256: fmt.Sprintf("%x", sha256.Sum256(body))}}}
			expectFileResponse(t, f.json("POST", transferRoute, member, r), 7, nil)
			r.Files[0].Path = "extras/info.txt"
			expectFileResponse(t, f.json("POST", transferRoute, outsider, r), 7, nil)
			j := f.transferAction(t, member, r)
			approved := f.transferAction(t, admin, transfer.Request{ID: j.ID, Action: "approve"})
			if approved.BaseCount != 1 || approved.BaseSize == 0 || approved.Reserved != approved.BaseSize+int64(len(body)) || len(approved.BaseFiles) != 0 {
				t.Fatal("incorrect append reservation")
			}
			f.transferAction(t, member, transfer.Request{ID: j.ID, Action: "start"})
			url := fmt.Sprintf("%s?id=%d&file=0&offset=0", transferRoute, j.ID)
			expectFileResponse(t, f.call("PUT", url, member, "application/octet-stream", bytes.NewReader(body), nil), 0, nil)
			f.transferAction(t, member, transfer.Request{ID: j.ID, Action: "finish"})
			deadline := time.Now().Add(15 * time.Second)
			for {
				result, err := transfer.Get(ctx, owner, false, j.ID)
				if err != nil || result.State == "failed" || time.Now().After(deadline) {
					t.Fatalf("%s append: %s %s %v", item.kind, result.State, result.Message, err)
				}
				if result.State == "done" {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
		after, models := catalog(member)
		if len(after.Datasets[0].Versions) != 2 || after.Datasets[0].Versions[0].FileCount != 2 || after.Datasets[0].Versions[1].FileCount != 1 ||
			len(models[0].Versions) != 2 || len(models[0].Versions[0].Files) != 2 || len(models[0].Versions[1].Files) != 1 {
			t.Fatal("append did not create independent versions")
		}
		if len(after.Datasets[0].Versions[0].Mounts) != 1 || len(models[0].Versions[0].Instances) != 1 {
			t.Fatal("appended versions lost active mount references")
		}
		for _, dir := range []string{datasetDir, modelDir} {
			dockerOutput(t, "exec", created.ContainerName, "sh", "-ec", `test "$(cat "$1/extras/info.txt")" = "new annotation" && ! touch "$1/extras/forbidden"`, "sh", dir)
		}
		if started != dockerOutput(t, "inspect", "--format", "{{.State.StartedAt}}", created.ContainerName) {
			t.Fatal("append restarted a running container")
		}
		scope, err := filemanager.OpenDatasets(model.DatasetPrivate, owner, false)
		if err != nil {
			t.Fatal(err)
		}
		defer scope.Close()
		manifest, err := scope.VerifyDatasetVersion(ctx, d.Datasets[0].Versions[0].ID)
		if err != nil || len(manifest) != 1 {
			t.Fatal("original dataset changed", err)
		}
		if _, err = modellibrary.ResolveMounts(f.db, owner, ids); err != nil {
			t.Fatal("original model changed", err)
		}
	})
	t.Run("member public uploads require approval before delivery", func(t *testing.T) {
		expectFileResponse(t, f.json("PUT", "/instance/storageQuota", admin, map[string]any{"kind": "public", "ownerId": 0, "limitGiB": 1}), 0, nil)
		data := []byte("public fixture")
		for _, kind := range []string{"dataset", "model"} {
			j := f.transferAction(t, member, transfer.Request{Action: "submit", Source: "local", Kind: kind, Visibility: "public", PublicRequest: true, Confirmed: true,
				Name: "Shared", Version: "v1", Reason: "synthetic", Files: []transfer.File{{Path: "shared.pt", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}}})
			send := func(code int) {
				url := fmt.Sprintf("%s?id=%d&file=0&offset=0", transferRoute, j.ID)
				expectFileResponse(t, f.call("PUT", url, member, "application/octet-stream", bytes.NewReader(data), nil), code, nil)
			}
			send(7)
			f.transferAction(t, admin, transfer.Request{ID: j.ID, Action: "approve"})
			f.transferAction(t, member, transfer.Request{ID: j.ID, Action: "start"})
			send(0)
			if done := f.transferAction(t, member, transfer.Request{ID: j.ID, Action: "finish"}); done.State != "done" {
				t.Fatal(done.State)
			}
		}
		var shared datasetlibrary.Library
		expectFileResponse(t, f.call("GET", "/instance/datasetLibrary?visibility=public", outsider, "", nil, nil), 0, &shared)
		_, models := catalog(outsider)
		if len(shared.Datasets) != 1 || shared.Datasets[0].Name != "Shared" || len(models) != 1 || models[0].Name != "Shared" {
			t.Fatal("public catalog mismatch")
		}
		t.Run("append to running public mounts", func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			stopped := make(chan struct{})
			go func() { defer close(stopped); transfer.Run(ctx) }()
			defer func() { cancel(); <-stopped }()
			pool, err := filemanager.OpenDatasets(model.DatasetPublic, 0, false)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			// Simulate an operator-registered tree larger than both the request
			// file limit and the test project quota, without materializing it.
			d := model.Dataset{Name: "Registered", Visibility: model.DatasetPublic, LastNumber: 1}
			if err = f.db.Create(&d).Error; err != nil {
				t.Fatal(err)
			}
			v := model.DatasetVersion{ID: 900001, DatasetID: d.ID, Number: 1, Visibility: d.Visibility, InPlacePath: "upstream", FileCount: 1601077, Size: 97017195666, Digest: strings.Repeat("a", 64)}
			if err = f.db.Create(&v).Error; err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(pool.LibraryRoot(), v.InPlacePath)
			if err = os.Mkdir(dir, 0755); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(dir, "shared.pt"), data, 0644); err != nil {
				t.Fatal(err)
			}
			dv := shared.Datasets[0].Versions[0]
			mv := models[0].Versions[0]
			bindings, err := modellibrary.ResolveMounts(f.db, owner, []uint{mv.ID})
			if err != nil || len(bindings) != 1 {
				t.Fatal("model resolution", err)
			}
			container := "append-" + uuid.NewString()[:10]
			dockerOutput(t, "run", "-d", "--network", "none", "--user", "100001:100001", "--group-add", "999999", "--name", container,
				"-v", dir+":/upstream:ro", "-v", filepath.Join(pool.LibraryRoot(), filemanager.DatasetVersionDirectory(dv.ID))+":/dataset:ro", "-v", bindings[0].Source+":/model:ro", tag, "sleep", "180")
			defer dockerOutput(t, "rm", "-f", container)
			for _, item := range []struct {
				kind, name, token, target string
				resource, version         uint
			}{
				{"dataset", d.Name, admin, "/upstream", d.ID, v.ID},
				{"dataset", "Shared", member, "/dataset", shared.Datasets[0].ID, dv.ID},
				{"model", "Shared", member, "/model", models[0].ID, mv.ID},
			} {
				r := transfer.Request{Action: "submit", Kind: item.kind, Name: item.name, Version: "v1", ResourceID: fmt.Sprint(item.resource), BaseVersionID: item.version,
					Source: "local", Visibility: "public", PublicRequest: true, Confirmed: true, Reason: "additional data", Files: []transfer.File{{Path: "shared.pt", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}}}
				expectFileResponse(t, f.json("POST", transferRoute, item.token, r), 7, nil)
				r.Files[0].Path = "extras/new.txt"
				j := f.transferAction(t, item.token, r)
				if item.token == member {
					if j.State != "pending" || j.ApprovedBy != 0 {
						t.Fatal("missing approval gate")
					}
					expectFileResponse(t, f.json("POST", transferRoute, member, transfer.Request{ID: j.ID, Action: "start"}), 7, nil)
					j = f.transferAction(t, admin, transfer.Request{ID: j.ID, Action: "approve"})
				}
				if j.State != "waiting" || j.ApprovedBy == 0 || j.Reserved != int64(len(data)) {
					t.Fatal("incorrect incremental reservation", item.target, j.State, j.Reserved)
				}
				f.transferAction(t, item.token, transfer.Request{ID: j.ID, Action: "start"})
				url := fmt.Sprintf("%s?id=%d&file=0&offset=0", transferRoute, j.ID)
				expectFileResponse(t, f.call("PUT", url, item.token, "application/octet-stream", bytes.NewReader(data), nil), 0, nil)
				dockerOutput(t, "exec", container, "test", "!", "-e", item.target+"/extras/new.txt")
				f.transferAction(t, item.token, transfer.Request{ID: j.ID, Action: "finish"})
				deadline := time.Now().Add(15 * time.Second)
				for {
					result, err := transfer.Get(ctx, j.OwnerID, false, j.ID)
					if err != nil || result.State == "failed" || time.Now().After(deadline) {
						t.Fatal(item.target, result.State, result.Message, err)
					}
					if result.State == "done" {
						break
					}
					time.Sleep(50 * time.Millisecond)
				}
				dockerOutput(t, "exec", container, "sh", "-ec", `test "$(cat "$1/shared.pt")" = "public fixture"; test "$(cat "$1/extras/new.txt")" = "public fixture"; ! touch "$1/extras/write"`, "sh", item.target)
				f.transferAction(t, item.token, transfer.Request{ID: j.ID, Action: "finish"})
				expectFileResponse(t, f.json("POST", transferRoute, item.token, r), 7, nil)
			}
			var updated model.DatasetVersion
			if err = f.db.First(&updated, v.ID).Error; err != nil || updated.FileCount != v.FileCount+1 || updated.Size != v.Size+int64(len(data)) || updated.Digest == v.Digest || len(updated.Manifest) != 0 {
				t.Fatal("incorrect upstream totals", err)
			}
			updated = model.DatasetVersion{}
			if err = f.db.First(&updated, dv.ID).Error; err != nil || len(updated.Manifest) != 2 || updated.FileCount != 2 {
				t.Fatal("dataset manifest", err)
			}
			if _, err = modellibrary.ResolveMounts(f.db, other, []uint{mv.ID}); err != nil {
				t.Fatal("public model did not validate", err)
			}
		})
	})
	expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", created.ID), member, "", nil, nil), 0, nil)
}
