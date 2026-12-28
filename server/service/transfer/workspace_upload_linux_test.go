package transfer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
)

func workspaceFixture(t *testing.T) (*deliveryFixture, uint) {
	t.Helper()
	d := newDelivery(t, 3)
	base := t.TempDir()
	t.Setenv("EVAL_WORKSPACE_ROOT", base)
	d.root = filepath.Join(base, "medai-tianqi-upload")
	if err := os.Mkdir(d.root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := global.GVA_DB.AutoMigrate(&instance.WorkDirectory{}, &instance.Instance{}); err != nil {
		t.Fatal(err)
	}
	owner := uint(12)
	dir := instance.WorkDirectory{Name: "upload", Path: d.root, OwnerID: &owner, OwnerAssigned: true}
	if err := global.GVA_DB.Create(&dir).Error; err != nil {
		t.Fatal(err)
	}
	capacity = func(_ context.Context, kind string, id uint) (int64, int64, uint64, error) {
		if kind != "workspace" || id != owner {
			return 0, 0, 0, errDenied
		}
		return 3, 100, 1, nil
	}
	target = func(_ context.Context, kind string, id, directory uint) (*filemanager.Scope, error) {
		if kind != "workspace" || id != owner || directory != dir.ID {
			return nil, errDenied
		}
		return filemanager.OpenWorkspace(d.root)
	}
	return d, dir.ID
}

func TestWorkspaceTransferWithoutReview(t *testing.T) {
	d, dir := workspaceFixture(t)
	r := sample()
	r.Kind, r.Version, r.DirectoryID, r.Destination = "workspace", "", dir, "train.py"
	r.Confirmed, r.Reason = false, ""
	j := d.action(r, "waiting")
	if j.ApprovedBy != 0 || !j.admitted() || j.Reserved != 3 || len(j.Events) != 1 {
		t.Fatal(j)
	}
	if _, err := Action(d.ctx, 1, true, Request{ID: j.ID, Action: "approve"}); !errors.Is(err, errState) {
		t.Fatal("unexpected review of a self-service upload", err)
	}
	r.Destination = "second"
	if _, err := Action(d.ctx, 12, false, r); !errors.Is(err, errCapacity) {
		t.Fatal("ignored existing reservation", err)
	}
	d.action(Request{ID: j.ID, Action: "start"}, "running")
	d.chunk(j.ID, 0, []byte("abc"))
	d.action(Request{ID: j.ID, Action: "finish"}, "done")
	data, err := os.ReadFile(filepath.Join(d.root, "train.py"))
	if err != nil || string(data) != "abc" || d.commits != 0 {
		t.Fatal("incorrect workspace delivery", err)
	}
	r.Source, r.SourceID, r.SourcePath, r.Files = "workspace", dir, "train.py", nil
	r.Destination = "copy.py"
	copyJob := d.action(r, "running")
	runJob(d.ctx, copyJob.ID)
	d.check(copyJob.ID, "done", 3, 0)
	for _, kind := range []string{"dataset", "model"} {
		r.Kind, r.Version = kind, "1"
		if _, err := Action(d.ctx, 12, false, r); !errors.Is(err, errInvalid) {
			t.Fatal("missing library declaration accepted", kind, err)
		}
		r.Confirmed, r.Reason = true, "training"
		job := d.action(r, "pending")
		if job.admitted() || job.Reserved != 0 {
			t.Fatal("workspace source bypassed library review", job)
		}
		r.Confirmed, r.Reason = false, ""
	}
}

func TestDirectWorkspaceUpload(t *testing.T) {
	d, dir := workspaceFixture(t)
	for _, name := range []string{"../escape", ".models/weights", ".medai-versions/1", ".medai-file-stage"} {
		if _, err := OpenWorkspaceUpload(d.ctx, 12, dir, name); err == nil {
			t.Fatal("invalid destination", name)
		}
	}
	if _, err := OpenWorkspaceUpload(d.ctx, 13, dir, "foreign"); err == nil {
		t.Fatal("foreign upload accepted")
	}
	open := func() *WorkspaceUpload {
		t.Helper()
		u, err := OpenWorkspaceUpload(d.ctx, 12, dir, "file")
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	u := open()
	if _, err := u.Write([]byte("abcd")); !errors.Is(err, ErrUploadSpace) || u.Finish(err) == nil {
		t.Fatal("quota not enforced", err)
	}
	u = open()
	if _, err := u.WriteAt([]byte("c"), 2); err != nil || u.Finish(nil) == nil {
		t.Fatal("incomplete upload", err)
	}
	u = open()
	if _, err := u.Write([]byte("a")); err != nil || u.Finish(context.Canceled) == nil {
		t.Fatal("disconnected upload", err)
	}
	if entries, err := os.ReadDir(d.root); err != nil || len(entries) != 0 {
		t.Fatal("failed upload left files", entries, err)
	}
	u = open()
	if _, err := u.WriteAt([]byte("bc"), 1); err != nil {
		t.Fatal(err)
	}
	_, err := u.WriteAt([]byte("a"), 0)
	if err = u.Finish(err); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(d.root, "file")); err != nil || string(data) != "abc" {
		t.Fatal("incorrect pipelined upload", err)
	}
	if _, err := OpenWorkspaceUpload(d.ctx, 12, dir, "file"); !errors.Is(err, filemanager.ErrExists) {
		t.Fatal("existing file not protected", err)
	}
	if jobs, err := List(d.ctx, 12, false); err != nil || len(jobs) != 0 {
		t.Fatal("direct upload created a transfer request", jobs, err)
	}
}
