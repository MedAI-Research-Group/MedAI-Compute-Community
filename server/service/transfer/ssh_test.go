//go:build linux

package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
)

func sshDraft() Request {
	r := sample()
	r.Files, r.Source = nil, "ssh"
	return r
}

func sshLogin(t *testing.T, ctx context.Context, id uint, code string) *SSHSession {
	t.Helper()
	s, err := AuthenticateSSH(ctx, id, []byte(code))
	if err != nil || s.OwnerID != 12 || s.ID != id {
		t.Fatal("task login failed", err)
	}
	return s
}

func TestSSHApprovalAndBinding(t *testing.T) {
	d := newDelivery(t, 3)
	ctx := d.ctx
	for _, bad := range []Request{{Kind: "model"}, {Kind: "dataset", Files: sample().Files}, {Kind: "dataset", Visibility: "public"}} {
		bad.Action, bad.Name, bad.Version, bad.Source, bad.Confirmed, bad.Reason = "submit", "MRI", "1", "ssh", true, "test"
		if _, err := Action(ctx, 12, false, bad); err == nil {
			t.Fatal("bad SSH request accepted")
		}
	}
	j := d.action(sshDraft(), "preparing")
	if j.SSHCode == "" || j.SSHCodeExpiresAt == nil {
		t.Fatal("missing one-time response")
	}
	rec, err := load(ctx, 12, false, j.ID)
	if err != nil || rec.Job.SSHCode != "" || rec.SSHBinding == "" {
		t.Fatal("plaintext persisted or missing binding")
	}
	raw, _ := json.Marshal(j)
	if bytes.Contains(raw, []byte(j.SSHCode)) {
		t.Fatal("credential exposed in job")
	}
	if _, err := Action(ctx, 1, true, Request{Action: "approve", ID: j.ID}); err == nil {
		t.Fatal("approved before manifest")
	}
	if _, err := ResetSSHCode(ctx, 1, j.ID); err == nil {
		t.Fatal("other user reset code")
	}
	if _, err := AuthenticateSSH(ctx, j.ID, []byte("invalid")); err == nil {
		t.Fatal("wrong code accepted")
	}
	s := sshLogin(t, ctx, j.ID, j.SSHCode)
	bad := sample().Files
	bad[0].Path = "../private"
	if err := s.prepare(ctx, sshManifest{Files: bad}); err == nil {
		t.Fatal("invalid manifest")
	}
	m := sshManifest{Files: sample().Files}
	if err := s.prepare(ctx, m); err != nil {
		t.Fatal(err)
	}
	if ready, err := s.begin(ctx); err != nil || ready != nil {
		t.Fatal("unexpected server readiness", err)
	}
	i := 0
	if s.receive(ctx, 0, &i, []byte("a")) == nil {
		t.Fatal("staged before approval")
	}
	d.check(j.ID, "pending", 0, 0)
	d.stage(0)
	code, err := ResetSSHCode(ctx, 12, j.ID)
	if err != nil || code == j.SSHCode {
		t.Fatal("failed to rotate")
	}
	if _, err := s.current(ctx); err == nil {
		t.Fatal("old session still valid")
	}
	if _, err := AuthenticateSSH(ctx, j.ID, []byte(j.SSHCode)); err == nil {
		t.Fatal("old code still valid")
	}
	s = sshLogin(t, ctx, j.ID, code)
	d.action(Request{Action: "approve", ID: j.ID}, "waiting")
	m.Files[0].Path = "other"
	if s.prepare(ctx, m) == nil {
		t.Fatal("changed manifest accepted")
	}
	if _, err := s.begin(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := Chunk(ctx, 12, j.ID, 0, 0, []byte("abc")); err == nil {
		t.Fatal("browser uploaded into SSH job")
	}
	recoverJobs(ctx)
	d.check(j.ID, "running", 0, 3)
	d.action(Request{Action: "pause", ID: j.ID}, "paused")
	if s.receive(ctx, 0, &i, []byte("abc")) == nil {
		t.Fatal("uploaded while paused")
	}
	d.action(Request{Action: "retry", ID: j.ID}, "running")
	if err := global.GVA_DB.Model(&system.SysUser{}).Where("id = ?", 12).Update("session_version", 2).Error; err != nil {
		t.Fatal(err)
	}
	if s.receive(ctx, 0, &i, []byte("abc")) == nil {
		t.Fatal("uploaded after session invalidation")
	}
	d.action(Request{Action: "cancel", ID: j.ID}, "cancelled")
	if _, err := ResetSSHCode(ctx, 12, j.ID); err == nil {
		t.Fatal("reissued after cancellation")
	}
}

func TestSSHDraftExpiry(t *testing.T) {
	d := newDelivery(t, 3)
	j := d.action(sshDraft(), "preparing")
	r, err := load(d.ctx, 12, false, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute)
	r.Job.SSHCodeExpiresAt = &past
	if err := r.save(d.ctx); err != nil {
		t.Fatal(err)
	}
	recoverJobs(d.ctx)
	r, err = load(d.ctx, 12, false, j.ID)
	if err != nil || r.State != "expired" || r.SSHBinding != "" {
		t.Fatal("stale draft", err)
	}
	j = d.action(sshDraft(), "preparing")
	d.action(Request{ID: j.ID, Action: "withdraw"}, "withdrawn")
	if _, err := AuthenticateSSH(d.ctx, j.ID, []byte(j.SSHCode)); err == nil {
		t.Fatal("withdrawn draft usable")
	}
}

func TestSSHDatasetDelivery(t *testing.T) {
	d := newDelivery(t, 6)
	ctx := d.ctx
	j := d.action(sshDraft(), "preparing")
	file := func(name, data string) File {
		return File{Path: name, Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data)))}
	}
	m := sshManifest{Folder: true, Files: []File{file("a", "abc"), file("b/empty", ""), file("b/sub", "def")}}
	header, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	s := sshLogin(t, ctx, j.ID, j.SSHCode)
	if err := s.prepare(ctx, m); err != nil {
		t.Fatal(err)
	}
	d.action(Request{ID: j.ID, Action: "approve"}, "waiting")
	run := func(data string) (string, error) {
		var out bytes.Buffer
		stream := struct {
			io.Reader
			io.Writer
		}{strings.NewReader(string(header) + "\n" + data), &out}
		err := sshLogin(t, ctx, j.ID, j.SSHCode).Serve(ctx, stream)
		return out.String(), err
	}
	if out, err := run("abcd"); err == nil || !strings.Contains(out, `"offsets":[0,0,0]`) {
		t.Fatal("missed interruption", out, err)
	}
	partial, err := Get(ctx, 12, false, j.ID)
	if err != nil || partial.Received != 4 || partial.State != "running" || partial.Files[2].Received != 1 || d.commits != 0 {
		t.Fatal("lost checkpoint", err)
	}
	if os.Geteuid() != 0 {
		t.Skip("publishing sets the dedicated reader group")
	}
	if out, err := run("ef"); err != nil || !strings.Contains(out, `"offsets":[3,0,1]`) || !strings.Contains(out, `"status":"done"`) {
		t.Fatal("resume failed", out, err)
	}
	done, err := Get(ctx, 12, false, j.ID)
	if err != nil || done.State != "done" || d.commits != 1 || done.Result != "/layout/datasets?versionId=42" {
		t.Fatal("delivery failed", err)
	}
	for _, f := range m.Files {
		data, err := os.ReadFile(filepath.Join(d.root, done.Destination, f.Path))
		if err != nil || file(f.Path, string(data)) != f {
			t.Fatal("wrong delivered file", err)
		}
	}
	if _, err := AuthenticateSSH(ctx, j.ID, []byte(j.SSHCode)); err == nil {
		t.Fatal("replayed completed task")
	}
	d.stage(0)
}
