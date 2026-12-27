//go:build linux

package transfer

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func approvedRemoteDelivery(t *testing.T) (*deliveryFixture, Job, *countedReads) {
	t.Helper()
	d := newDelivery(t, 3)
	p, reads := fakeSource(t)
	p.Manifest = filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(p.Manifest, []byte(`{"study/scan":"`+abcHash+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	sourceFiles(t, p)
	seed, err := connectSource(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer seed.Close()
	if err := seed.client.MkdirAll("/published/study"); err != nil {
		t.Fatal(err)
	}
	file, err := seed.client.Create("/published/study/scan")
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.Write([]byte("abc"))
	if closeErr := file.Close(); err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	g, err := GrantSource(t.Context(), Request{OwnerID: 12, Source: "remote", Label: "data", Profile: "lab", Path: "study"})
	if err != nil {
		t.Fatal(err)
	}
	req := sample()
	req.Source, req.SourceID, req.SourcePath, req.Files = "remote", g.ID, "scan", nil
	request, cancel := context.WithCancel(t.Context())
	defer cancel()
	pending, err := Action(request, 12, false, req)
	if err != nil {
		t.Fatal(err)
	}
	recoverJobs(t.Context())
	d.check(pending.ID, "pending", 0, 0)
	d.stage(0)
	if reads.reads.Load() != 0 {
		t.Fatal("opened remote content before approval")
	}
	d.action(Request{ID: pending.ID, Action: "approve"}, "running")
	cancel()
	j := d.check(pending.ID, "running", 0, 3)
	if j.Files[0].SHA256 != abcHash || reads.reads.Load() != 0 {
		t.Fatal("expected manifest digest and metadata-only approval", j.Files)
	}
	return d, j, reads
}

func TestRemoteDeliveryResume(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("publishing sets the dedicated reader group")
	}
	d, j, reads := approvedRemoteDelivery(t)
	// Disconnect after the first byte has been durably acknowledged.
	src, err := OpenSource(t.Context(), &j, j.Files[0])
	if err != nil {
		t.Fatal(err)
	}
	err = copyFile(t.Context(), &j, 0, io.LimitReader(src, 1), make([]byte, 1))
	src.Close()
	if !errors.Is(err, errSource) {
		t.Fatalf("expected interrupted copy, got %v", err)
	}
	d.check(j.ID, "running", 1, 3)
	d.stage(1)
	opens := reads.reads.Load()
	recoverJobs(t.Context())
	recoverJobs(t.Context())
	done := d.check(j.ID, "done", 3, 0)
	if reads.reads.Load() != opens+1 || d.commits != 1 || done.Result != "/layout/datasets?versionId=42" {
		t.Fatal(done, reads.reads.Load(), d.commits)
	}
	b, err := os.ReadFile(filepath.Join(d.root, done.Destination, "scan"))
	if err != nil || string(b) != "abc" {
		t.Fatalf("published content %q: %v", b, err)
	}
	d.stage(0)
}

func TestRemoteDeliveryRevoked(t *testing.T) {
	d, j, reads := approvedRemoteDelivery(t)
	if err := RevokeSource(t.Context(), j.SourceID); err != nil {
		t.Fatal(err)
	}
	recoverJobs(t.Context())
	failed := d.check(j.ID, "failed", 0, 0)
	if failed.ExpiresAt != nil || reads.reads.Load() != 0 || d.commits != 0 {
		t.Fatal(failed, reads.reads.Load(), d.commits)
	}
	if _, err := os.Stat(filepath.Join(d.root, j.Destination, "scan")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("delivered revoked source", err)
	}
	d.stage(0)
}
