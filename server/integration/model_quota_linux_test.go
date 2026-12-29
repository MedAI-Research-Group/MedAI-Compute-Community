package integration

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modeldelivery"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"golang.org/x/sys/unix"
)

// Project IDs are filesystem-wide. Only run on the disposable quota runner.
func TestModelProjectQuota(t *testing.T) {
	root := os.Getenv("MEDAI_TEST_PROJECT_ROOT")
	if root == "" || os.Getenv("MEDAI_TEST_SYSTEM_DISK") != "supported" {
		t.Skip("requires disposable project quotas")
	}
	if !strings.HasPrefix(root, "/tmp/medai-docker.") || !strings.HasSuffix(root, "/data/medai-quota-test") || filepath.Clean(root) != root || os.Getenv("MEDAI_TEST_ISOLATED_NETWORK") != "1" {
		t.Fatal("requires disposable storage runner")
	}
	f := newFileFixture(t)
	dir, err := os.MkdirTemp(root, "models-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("EVAL_DATASETS_ROOT", dir)
	t.Setenv("MEDAI_PROJECT_QUOTA", "1")
	login := f.memberLogin(t)
	owner, member := login(1)
	_, other := login(2)
	adminID, admin := f.tokenFor(t, system.MedAIAdminAuthority)
	for _, kind := range []string{"private", "public"} {
		expectFileResponse(t, f.json("PUT", "/instance/storageQuota", admin, map[string]any{"kind": kind, "ownerId": 0, "limitGiB": 1}), 0, nil)
	}
	scope, err := filemanager.OpenWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	used := func(id uint32) uint64 {
		t.Helper()
		limit, n, err := scope.ProjectQuota(id, 0)
		if err != nil || limit != 1 {
			t.Fatalf("project %d: limit=%d usage=%d err=%v", id, limit, n, err)
		}
		return n
	}
	private, public := 2000000+uint32(owner), uint32(3000000)
	before, shared := used(private), used(public)
	ctx := t.Context()
	data := bytes.Repeat([]byte("model-v1"), 1<<16)
	const name = "nested/weights.ckpt"
	file := transfer.File{Path: name, Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	j, err := transfer.Action(ctx, owner, false, transfer.Request{
		Action: "submit", Kind: "model", Visibility: "private", Source: "local",
		Confirmed: true, Reason: "training", Name: "Synthetic", Version: "v1",
		Folder: true, Files: []transfer.File{file},
	})
	if err != nil || j.State != "pending" {
		t.Fatalf("submit: %s %v", j.State, err)
	}
	if _, err := transfer.Chunk(ctx, owner, j.ID, 0, 0, data); err == nil {
		t.Fatal("upload before approval")
	}
	action := func(op, state string) transfer.Job {
		t.Helper()
		actor := owner
		if op == "approve" {
			actor = adminID
		}
		job, err := transfer.Action(ctx, actor, actor == adminID, transfer.Request{Action: op, ID: j.ID})
		if err != nil || job.State != state {
			t.Fatalf("%s: %s %v", op, job.State, err)
		}
		return job
	}
	// Leave less than one model available without writing a GiB of test data.
	half := len(data) / 2
	fill := func(kind string, account uint, project uint32) (string, func()) {
		t.Helper()
		target, err := instance.TransferTarget(ctx, kind, account, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer target.Close()
		root := target.LibraryRoot()
		filler, err := os.CreateTemp(root, "quota-")
		if err != nil {
			t.Fatal(err)
		}
		defer filler.Close()
		baseline := used(project)
		if err := unix.Fallocate(int(filler.Fd()), 0, 0, (1<<30)-int64(baseline)-int64(half)); err != nil {
			t.Fatal(err)
		}
		if used(project) <= (1<<30)-uint64(len(data)) {
			t.Fatalf("%s allocation not charged to project %d", kind, project)
		}
		return root, func() {
			t.Helper()
			if err := os.Truncate(filler.Name(), 0); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filler.Name()); err != nil {
				t.Fatal(err)
			}
			waitProjectUsage(t, scope, project, baseline)
		}
	}
	privateRoot, release := fill("private", owner, private)
	if _, err := transfer.Action(ctx, adminID, true, transfer.Request{Action: "approve", ID: j.ID}); err == nil || !strings.Contains(err.Error(), "硬配额") {
		t.Fatalf("expected insufficient private quota, got %v", err)
	}
	release()
	action("approve", "waiting")
	action("start", "running")
	chunk := func(offset, end int) {
		t.Helper()
		n, err := transfer.Chunk(ctx, owner, j.ID, 0, int64(offset), data[offset:end])
		if err != nil || n != int64(end) {
			t.Fatalf("chunk %d:%d: %d %v", offset, end, n, err)
		}
	}
	chunk(0, half)
	action("pause", "paused")
	if used(private) < before+uint64(half) || used(public) != shared {
		t.Fatal("staged payload not charged to private project")
	}
	if _, err := transfer.Chunk(ctx, owner, j.ID, 0, int64(half), data[half:]); err == nil {
		t.Fatal("upload while paused")
	}
	resumed := action("start", "running")
	if resumed.Received != int64(half) || resumed.Files[0].Received != int64(half) {
		t.Fatal("resume lost progress")
	}
	chunk(0, half)
	chunk(half, len(data))
	done := action("finish", "done")
	// The staged verification receipt shares the private project. XFS may
	// still charge its unlinked blocks after finish returns. Establish the
	// baseline against the live tree before testing any publication attempt.
	collection, err := instance.TransferTarget(ctx, "private", owner, 0)
	if err != nil {
		t.Fatal(err)
	}
	live, err := collection.Usage(ctx)
	collection.Close()
	if err != nil || live.Bytes != uint64(len(data)) {
		t.Fatalf("unexpected private files after delivery: %d bytes, err=%v", live.Bytes, err)
	}
	waitProjectUsage(t, scope, private, live.DiskBytes)
	charged := used(private)
	if charged != live.DiskBytes || charged < before+uint64(len(data)) || used(public) != shared {
		t.Fatal("incorrect private project accounting")
	}
	if again := action("finish", "done"); again.Result != done.Result || used(private) != charged {
		t.Fatal("duplicate delivery")
	}
	list := func(token string) []modellibrary.Model {
		t.Helper()
		var models []modellibrary.Model
		expectFileResponse(t, f.call("GET", "/models", token, "", nil, nil), 0, &models)
		return models
	}
	own := list(member)
	if len(own) != 1 || len(own[0].Versions) != 1 || len(list(other)) != 0 {
		t.Fatal("wrong private catalog")
	}
	v := own[0].Versions[0]
	if done.Result != fmt.Sprintf("/layout/models?versionId=%d", v.ID) {
		t.Fatal(done.Result)
	}
	var review modellibrary.Review
	expectFileResponse(t, f.json("POST", "/models/reviews", member, modellibrary.Application{VersionID: v.ID, Source: "synthetic", License: "CC0", Purpose: "training", Restrictions: "none"}), 0, &review)
	decide := func(op string) {
		t.Helper()
		expectFileResponse(t, f.json("POST", "/models/reviews/decision", admin, map[string]any{"id": review.ID, "action": op, "background": true}), 0, nil)
		modellibrary.ProcessPublications(t.Context(), f.db, modeldelivery.WithPublicSpace)
	}
	pubRoot, release := fill("public", 0, public)
	decide("approve")
	if rows, err := modellibrary.Reviews(f.db); err != nil || len(rows) != 1 || rows[0].Status != "failed" ||
		!strings.Contains(rows[0].Reason, "配额") || rows[0].FileCount != len(v.Files) || len(rows[0].Files) != 0 {
		t.Fatalf("failed review should retain counts without exposing files: %+v %v", rows, err)
	}
	if len(list(other)) != 0 {
		t.Fatal("failed publication leaked to another member")
	}
	if now := used(private); now != charged {
		t.Fatalf("failed publication changed private project usage from %d to %d", charged, now)
	}
	original := filepath.Join(privateRoot, done.Destination, name)
	if content, err := os.ReadFile(original); err != nil || !bytes.Equal(content, data) {
		t.Fatal("failed publication damaged the original")
	}
	release()
	baseline := used(public)
	decide("retry")
	published := used(public)
	decide("approve")
	catalog := list(other)
	if published < baseline+uint64(len(data)) || used(public) != published || used(private) != charged || len(catalog) != 1 || len(catalog[0].Versions) != 1 {
		t.Fatal("incorrect public project accounting or duplicate publication")
	}
	copyPath := filepath.Join(pubRoot, ".models", fmt.Sprintf("review-%d", review.ID), name)
	check := func(path string) os.FileInfo {
		t.Helper()
		content, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(content, data) {
			t.Fatalf("invalid payload %s: %v", path, err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	if os.SameFile(check(original), check(copyPath)) {
		t.Fatal("public copy aliases private original")
	}
	expectFileResponse(t, f.json("DELETE", "/models", member, map[string]any{"modelId": own[0].ID, "versionId": v.ID, "confirm": true}), 0, nil)
	check(copyPath)
	waitProjectUsage(t, scope, private, charged-1)
	if used(public) != published {
		t.Fatal("private deletion affected wrong project")
	}
	// A missing shard must release admission and staging so a corrected
	// request with the same model name can be submitted immediately.
	{
		index := []byte(`{"weight_map":{"w":"missing.ckpt"}}`)
		req := transfer.Request{
			Action: "submit", Kind: "model", Visibility: "private", Source: "local",
			Confirmed: true, Reason: "training", Name: "Incomplete", Version: "v1", Folder: true,
			Files: []transfer.File{file, {
				Path: "nested/model.ckpt.index.json", Size: int64(len(index)), SHA256: fmt.Sprintf("%x", sha256.Sum256(index)),
			}},
		}
		j, err = transfer.Action(ctx, owner, false, req)
		if err != nil {
			t.Fatal(err)
		}
		action("approve", "waiting")
		action("start", "running")
		chunk(0, len(data))
		if _, err := transfer.Chunk(ctx, owner, j.ID, 1, 0, index); err != nil {
			t.Fatal(err)
		}
		if _, err := transfer.Action(ctx, owner, false, transfer.Request{Action: "finish", ID: j.ID}); err == nil {
			t.Fatal("incomplete folder delivered")
		}
		failed, err := transfer.Get(ctx, owner, false, j.ID)
		if err != nil || failed.State != "failed" || failed.ExpiresAt != nil || failed.Reserved != 0 || failed.Result != "" {
			t.Fatal("incomplete folder retained admission", failed, err)
		}
		if _, err := os.Stat(filepath.Join(privateRoot, failed.Destination)); !os.IsNotExist(err) {
			t.Fatal("incomplete folder published", err)
		}
		req.Files = []transfer.File{file}
		j, err = transfer.Action(ctx, owner, false, req)
		if err != nil {
			t.Fatal("corrected application blocked", err)
		}
		action("withdraw", "withdrawn")
	}

	// Use this disposable XFS mount to exercise upgrading existing projects.
	t.Setenv("MEDAI_UNLIMITED_LIBRARIES", "1")
	if err := instance.SyncLibraryProjects(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := scope.UncappedLibraryUsage(1000000+uint32(owner), true); err == nil {
		t.Fatal("workspace limit can be cleared through the library path")
	}
	for _, tc := range []struct {
		kind    string
		owner   uint
		project uint32
	}{{"private", owner, private}, {"public", 0, public}} {
		usage, err := instance.LibraryUsage(ctx, model.DatasetVisibility(tc.kind), tc.owner)
		if err != nil || !usage.Unlimited || !usage.Enforced || usage.LimitGiB != 0 || tc.kind == "public" && usage.UsedBytes < uint64(len(data)) {
			t.Fatalf("%s accounting after sync: %+v %v", tc.kind, usage, err)
		}
		// Even a reintroduced kernel limit must be removed on admission.
		if _, _, err := scope.ProjectQuota(tc.project, 1); err != nil {
			t.Fatal(err)
		}
		available, disk, _, err := instance.TransferCapacity(ctx, tc.kind, tc.owner)
		if err != nil || available != disk || disk <= 0 {
			t.Fatalf("%s: available=%d disk=%d err=%v", tc.kind, available, disk, err)
		}
		if _, err := scope.UncappedLibraryUsage(tc.project, false); err != nil {
			t.Fatal(err)
		}
		expectFileResponse(t, f.json("PUT", "/instance/storageQuota", admin, map[string]any{"kind": tc.kind, "ownerId": 0, "limitGiB": 1}), 7, nil)
	}
	t.Setenv("MEDAI_UNLIMITED_LIBRARIES", "")
	for kind, id := range map[string]uint{"private": owner, "public": 0} {
		if _, _, _, err := instance.TransferCapacity(ctx, kind, id); err != nil {
			t.Fatal(err)
		}
	}
	used(private)
	used(public)
}
