//go:build linux

package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
)

type deliveryFixture struct {
	t        *testing.T
	ctx      context.Context
	root     string
	commits  int
	failOnce bool
}

func newDelivery(t *testing.T, quota int64) *deliveryFixture {
	t.Helper()
	ctx := setup(t)
	if err := global.GVA_DB.Model(&system.SysUser{}).Where("id = ?", 12).Updates(map[string]any{
		"authority_id": system.MedAIMemberAuthority, "compute_role": "member", "local_self_service": true, "session_version": 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	t.Setenv("EVAL_DATASETS_ROOT", base)
	d := &deliveryFixture{t: t, ctx: ctx, root: filepath.Join(base, ".medai-dataset-collections/private/12")}
	oldCapacity, oldTarget, oldLibraries, oldWake := capacity, target, libraries, wake
	t.Cleanup(func() { capacity, target, libraries, wake = oldCapacity, oldTarget, oldLibraries, oldWake })
	wake = make(chan struct{}, 1)
	capacity = func(_ context.Context, kind string, owner uint) (int64, int64, uint64, error) {
		if kind != "private" || owner != 12 {
			return 0, 0, 0, errCapacity
		}
		return quota, 1 << 30, 1, nil
	}
	target = func(_ context.Context, kind string, owner, dir uint) (*filemanager.Scope, error) {
		if kind != "private" || owner != 12 || dir != 0 {
			return nil, errDenied
		}
		return filemanager.OpenDatasets(instance.DatasetPrivate, owner, true)
	}
	libraries = map[string]library{}
	for _, kind := range []string{"dataset", "model"} {
		Register(kind, func(_ context.Context, j *Job) (string, error) {
			if j.Kind == "model" {
				return ".models/task-" + j.Version, nil
			}
			return ".medai-versions/" + j.Version, nil
		}, func(_ context.Context, j *Job) (uint, error) {
			d.commits++
			if d.failOnce {
				d.failOnce = false
				return 0, errors.New("registration unavailable")
			}
			return 42, nil
		})
	}
	return d
}

func (d *deliveryFixture) action(r Request, state string) Job {
	d.t.Helper()
	actor := uint(12)
	if r.Action == "approve" {
		actor = 1
	}
	j, err := Action(d.ctx, actor, actor == 1, r)
	if err != nil || j.State != state {
		d.t.Fatalf("%s: got %q, want %q: %v", r.Action, j.State, state, err)
	}
	return j
}

func (d *deliveryFixture) start(r Request) uint {
	d.t.Helper()
	id := d.action(r, "pending").ID
	d.action(Request{ID: id, Action: "approve"}, "waiting")
	d.action(Request{ID: id, Action: "start"}, "running")
	return id
}

func (d *deliveryFixture) check(id uint, state string, received, reserved int64) Job {
	d.t.Helper()
	j, err := Get(d.ctx, 12, false, id)
	if err != nil || j.ID != id || j.State != state || j.Received != received || j.Reserved != reserved || len(j.Files) != 1 || j.Files[0].Received != received {
		d.t.Fatalf("job %d: %+v, %v", id, j, err)
	}
	return j
}

func (d *deliveryFixture) stage(want int) {
	d.t.Helper()
	paths, err := filepath.Glob(filepath.Join(filepath.Dir(d.root), ".medai-file-transfer-*"))
	if err != nil || len(paths) != want {
		d.t.Fatalf("staging: %v, want %d: %v", paths, want, err)
	}
}

func (d *deliveryFixture) chunk(id uint, offset int64, b []byte) {
	d.t.Helper()
	n, err := Chunk(d.ctx, 12, id, 0, offset, b)
	if err != nil || n != offset+int64(len(b)) {
		d.t.Fatalf("chunk at %d: received %d: %v", offset, n, err)
	}
}

func TestDeliveryConcurrentApprovalAndCancel(t *testing.T) {
	d := newDelivery(t, 3)
	model := sample()
	model.Kind = "model"
	ids := []uint{d.action(sample(), "pending").ID, d.action(model, "pending").ID}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, id := range ids {
		go func() {
			<-start
			_, err := Action(d.ctx, 1, true, Request{ID: id, Action: "approve"})
			results <- err
		}()
	}
	close(start)
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, errCapacity) || b == nil && errors.Is(a, errCapacity)) {
		t.Fatalf("approval errors: %v, %v", a, b)
	}
	jobs, err := List(d.ctx, 12, false)
	if err != nil || len(jobs) != 2 {
		t.Fatal(jobs, err)
	}
	winner, other := jobs[0], jobs[1]
	if winner.State != "waiting" {
		winner, other = other, winner
	}
	d.check(winner.ID, "waiting", 0, 3)
	d.check(other.ID, "pending", 0, 0)
	d.action(Request{ID: winner.ID, Action: "start"}, "running")
	d.chunk(winner.ID, 0, []byte("a"))
	d.stage(1)
	d.action(Request{ID: winner.ID, Action: "cancel"}, "cancelled")
	d.check(winner.ID, "cancelled", 1, 0)
	d.stage(0)
	d.action(Request{ID: other.ID, Action: "approve"}, "waiting")
}

func TestDeliveryResumeAndRecover(t *testing.T) {
	d := newDelivery(t, 3)
	id := d.start(sample())
	d.chunk(id, 0, []byte("a"))
	d.action(Request{ID: id, Action: "pause"}, "paused")
	if _, err := Chunk(d.ctx, 12, id, 0, 1, []byte("bc")); err == nil {
		t.Fatal("accepted while paused")
	}
	d.check(id, "paused", 1, 3)
	d.action(Request{ID: id, Action: "start"}, "running")
	d.chunk(id, 0, []byte("a"))
	for _, tc := range []struct {
		off  int64
		data string
	}{{0, "x"}, {2, "c"}, {1, "bcd"}} {
		if _, err := Chunk(d.ctx, 12, id, 0, tc.off, []byte(tc.data)); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
	finish := Request{ID: id, Action: "finish"}
	if _, err := Action(d.ctx, 12, false, finish); err == nil {
		t.Fatal("accepted incomplete upload")
	}
	d.check(id, "running", 1, 3)
	d.chunk(id, 1, []byte("bc"))
	if os.Geteuid() != 0 {
		t.Skip("publishing sets the dedicated reader group")
	}
	d.failOnce = true
	if _, err := Action(d.ctx, 12, false, finish); err == nil || d.commits != 1 {
		t.Fatal("missing registration failure", err, d.commits)
	}
	j := d.check(id, "verifying", 3, 3)
	path := filepath.Join(d.root, j.Destination, "scan")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	d.stage(1)
	// A rename may have succeeded just before a crash. The receipt must
	// survive a temporarily unavailable target, even after expiry.
	record, err := load(d.ctx, 12, false, id)
	if err != nil || !record.Publishing {
		t.Fatal("missing durable publication intent", err)
	}
	past := time.Now().Add(-time.Hour)
	record.Job.ExpiresAt = &past
	if err := record.save(d.ctx); err != nil {
		t.Fatal(err)
	}
	open := target
	target = func(context.Context, string, uint, uint) (*filemanager.Scope, error) { return nil, errCapacity }
	recoverJobs(d.ctx)
	d.check(id, "verifying", 3, 3)
	d.stage(1)
	target = open
	recoverJobs(d.ctx)
	recoverJobs(d.ctx)
	done := d.check(id, "done", 3, 0)
	again := d.action(finish, "done")
	if done.Result != "/layout/datasets?versionId=42" || again.Result != done.Result || d.commits != 2 {
		t.Fatal(done, again, d.commits)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("published file replaced", err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "abc" {
		t.Fatal(string(b), err)
	}
	d.stage(0)
}

func TestDeliveryBadDigest(t *testing.T) {
	d := newDelivery(t, 3)
	id := d.start(sample())
	d.chunk(id, 0, []byte("abd"))
	d.stage(1)
	if _, err := Action(d.ctx, 12, false, Request{ID: id, Action: "finish"}); err == nil {
		t.Fatal("accepted corrupt content")
	}
	j := d.check(id, "failed", 3, 0)
	if j.ExpiresAt != nil || d.commits != 0 {
		t.Fatal(j, d.commits)
	}
	if _, err := os.Stat(filepath.Join(d.root, j.Destination)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("destination exists", err)
	}
	d.stage(0)
}

func TestDeliveryOver100MiB(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("publishing sets the dedicated reader group")
	}
	const size = 101 << 20
	d := newDelivery(t, size)
	r := sample()
	r.Files[0].Size = size
	// SHA-256 of 101 MiB of zero bytes.
	r.Files[0].SHA256 = "f1753a034bbd26e9458921b121c32d4750b9f7e5ef8adbbb337dcc96283ef40a"
	id := d.start(r)
	buf := make([]byte, ChunkSize)
	for off := int64(0); off < size; off += ChunkSize {
		d.chunk(id, off, buf[:min(ChunkSize, size-off)])
	}
	j := d.action(Request{ID: id, Action: "finish"}, "done")
	info, err := os.Stat(filepath.Join(d.root, j.Destination, "scan"))
	if err != nil || info.Size() != size || d.commits != 1 {
		t.Fatal(info, err, d.commits)
	}
	d.stage(0)
}

func TestDeliveryServerCopy(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		t.Run(fmt.Sprintf("revoked=%t", revoke), func(t *testing.T) {
			if !revoke && os.Geteuid() != 0 {
				t.Skip("publishing sets the dedicated reader group")
			}
			d := newDelivery(t, 3)
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "allowed"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "allowed", "scan"), []byte("abc"), 0600); err != nil {
				t.Fatal(err)
			}
			sourceFiles(t, sourceProfile{Source: "server", Root: root})
			g, err := GrantSource(d.ctx, Request{OwnerID: 12, Source: "server", Label: "lab", Profile: "lab", Path: "allowed"})
			if err != nil {
				t.Fatal(err)
			}
			r := sample()
			r.Source, r.SourceID, r.SourcePath = "server", g.ID, "scan"
			id := d.action(r, "pending").ID
			j := d.action(Request{ID: id, Action: "approve"}, "running")
			if _, err := Chunk(d.ctx, 12, id, 0, 0, []byte("abc")); err == nil {
				t.Fatal("accepted client bytes for server source")
			}
			if revoke {
				if err := RevokeSource(d.ctx, g.ID); err != nil {
					t.Fatal(err)
				}
			}
			recoverJobs(d.ctx)
			path := filepath.Join(d.root, j.Destination, "scan")
			if revoke {
				d.check(id, "failed", 0, 0)
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) || d.commits != 0 {
					t.Fatal("delivered revoked source", err, d.commits)
				}
			} else {
				d.check(id, "done", 3, 0)
				if b, err := os.ReadFile(path); err != nil || string(b) != "abc" || d.commits != 1 {
					t.Fatal(string(b), err, d.commits)
				}
			}
			d.stage(0)
		})
	}
}

func TestDeliveryExpiryDuringVerification(t *testing.T) {
	d := newDelivery(t, 3)
	id := d.start(sample())
	d.chunk(id, 0, []byte("abc"))
	record, err := load(d.ctx, 12, false, id)
	if err != nil {
		t.Fatal(err)
	}
	record.Job.transition(0, "verifying", "正在校验")
	past := time.Now().Add(-time.Hour)
	record.Job.ExpiresAt = &past
	if err := record.save(d.ctx); err != nil {
		t.Fatal(err)
	}
	open := target
	target = func(context.Context, string, uint, uint) (*filemanager.Scope, error) { return nil, errCapacity }
	recoverJobs(d.ctx)
	d.check(id, "expired", 3, 0)
	target = open
	recoverJobs(d.ctx)
	d.stage(0)
	if d.commits != 0 {
		t.Fatal("published after expiry")
	}
}

func TestDeliveryIncompleteModel(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("publishing sets the dedicated reader group")
	}
	d := newDelivery(t, 3)
	old := verifiers
	t.Cleanup(func() { verifiers = old })
	verifiers = map[string]verifier{}
	checked := false
	RegisterVerifier("model", func(_ context.Context, j *Job, root *os.Root) error {
		data, err := root.ReadFile(j.Files[0].Path)
		if err != nil || string(data) != "abc" {
			t.Fatal("incorrect staging payload", err)
		}
		checked = true
		return errors.New("missing model shard")
	})
	r := sample()
	r.Kind = "model"
	r.Files[0].Path = "weights.ckpt"
	id := d.start(r)
	d.chunk(id, 0, []byte("abc"))
	if _, err := Action(d.ctx, 12, false, Request{ID: id, Action: "finish"}); err == nil || !checked {
		t.Fatal("missing model validation", err)
	}
	recoverJobs(d.ctx)
	j := d.check(id, "failed", 3, 0)
	if d.commits != 0 || j.ExpiresAt != nil {
		t.Fatal("incomplete model retained", j)
	}
	if _, err := os.Stat(filepath.Join(d.root, j.Destination)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("incomplete model published", err)
	}
	d.stage(0)
}

func TestPublicCopySharesCapacityWithoutBlockingAdmission(t *testing.T) {
	ctx := setup(t)
	old := capacity
	defer func() { capacity = old }()
	free := int64(100)
	capacity = func(context.Context, string, uint) (int64, int64, uint64, error) { return free, free, 1, nil }
	err := WithPublicSpace(ctx, 60, func(copyCtx context.Context) error {
		if !admission.TryLock() {
			t.Fatal("copy held the admission lock")
		}
		admission.Unlock()
		if _, err := filemanager.PublicationWriter(copyCtx, io.Discard).Write(make([]byte, 20)); err != nil {
			return err
		}
		free -= 20
		for _, pool := range []string{"private", "public"} {
			if n, _, err := available(ctx, pool, 0, 0); err != nil || n != 40 {
				t.Fatal(pool, n, err)
			}
		}
		if err := WithPublicSpace(ctx, 41, func(context.Context) error { return nil }); !errors.Is(err, errCapacity) {
			t.Fatal(err)
		}
		return errConflict
	})
	if !errors.Is(err, errConflict) {
		t.Fatal(err)
	}
	if n, _, err := available(ctx, "public", 0, 0); err != nil || n != free {
		t.Fatal(n, err)
	}
}

func TestPrivateCopyReservesOwnerQuotaAndSharedDisk(t *testing.T) {
	ctx := setup(t)
	old := capacity
	defer func() { capacity = old }()
	capacity = func(context.Context, string, uint) (int64, int64, uint64, error) { return 100, 140, 1, nil }
	err := WithPrivateSpace(ctx, 12, 60, func(context.Context) error {
		for _, c := range []struct {
			pool  string
			owner uint
			want  int64
		}{{"private", 12, 40}, {"private", 17, 80}, {"public", 0, 80}} {
			if got, _, err := available(ctx, c.pool, c.owner, 0); err != nil || got != c.want {
				t.Fatal(c, got, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
