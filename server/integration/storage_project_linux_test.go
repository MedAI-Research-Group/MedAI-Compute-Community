package integration

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"golang.org/x/sys/unix"
)

// XFS may reclaim an unlinked inode after the remove call returns. Observe
// the kernel counters before testing the next admission, without retrying it.
func waitProjectUsage(t *testing.T, scope *filemanager.Scope, project uint32, maxBytes uint64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, used, err := scope.ProjectQuota(project, 0)
		if err != nil {
			t.Fatal(err)
		}
		if used <= maxBytes {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("project %d still uses %d bytes, expected at most %d", project, used, maxBytes)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// Called only inside the disposable XFS runner. Direct allocations exercise
// kernel enforcement independently of the HTTP admission path.
func (f fileFixture) checkProjectDatasets(t *testing.T) {
	login := f.memberLogin(t)
	owner, a := login(1)
	_, b := login(2)
	endpoint := func(action string) string { return datasetScopeFiles(action, "private", "") }
	// Seed pre-existing, unversioned files in the real private project.
	// Members can still read and remove them, but cannot create or edit them.
	scope, err := instance.TransferTarget(t.Context(), "private", owner, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	path := scope.LibraryRoot()
	for _, name := range []string{"one", "two", "retained"} {
		if err := scope.Create(name, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := scope.Save("retained", "original", nil); err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.json("POST", endpoint("create"), a, map[string]string{"path": "unapproved"}), 7, nil)
	allocate := func(name string, size int64) error {
		f, err := os.OpenFile(filepath.Join(path, name), os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		return unix.Fallocate(int(f.Fd()), 0, 0, size)
	}
	results := make(chan error, 2)
	for _, name := range []string{"one", "two"} {
		go func() { results <- allocate(name, 600<<20) }()
	}
	x, y := <-results, <-results
	if x == nil {
		x, y = y, x
	}
	if y != nil || !(errors.Is(x, unix.EDQUOT) || errors.Is(x, unix.ENOSPC)) {
		t.Fatalf("concurrent allocation: %v %v", x, y)
	}
	set := func(limit any) {
		expectFileResponse(t, f.json("PUT", "/instance/storageQuota", f.admin, map[string]any{"kind": "private", "ownerId": owner, "limitGiB": limit}), 0, nil)
	}
	set(2)
	for _, name := range []string{"one", "two"} {
		if err := allocate(name, 600<<20); err != nil {
			t.Fatal(err)
		}
	}
	set(nil)
	// A quota refresh must read the project counter even for a large library.
	// IN_ACCESS on a directory detects enumeration, unlike opening it for ioctl.
	watch, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(watch)
	if _, err := unix.InotifyAddWatch(watch, path, unix.IN_ACCESS); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Accounts []struct {
			Private struct {
				Enforced  bool
				UsedBytes uint64
			}
		}
	}
	expectFileResponse(t, f.call("GET", "/instance/storageQuota", a, "", nil, nil), 0, &report)
	if len(report.Accounts) != 1 || !report.Accounts[0].Private.Enforced || report.Accounts[0].Private.UsedBytes < 1200<<20 {
		t.Fatalf("expected allocated project blocks: %+v", report)
	}
	if _, err := unix.Read(watch, make([]byte, 4096)); !errors.Is(err, unix.EAGAIN) {
		t.Fatalf("quota refresh read the dataset directory: %v", err)
	}
	expectFileResponse(t, f.json("PUT", endpoint("content"), a, map[string]string{"path": "retained", "content": "must not replace"}), 7, nil)
	data := make([]byte, 65536)
	submit := func(token string) uint {
		t.Helper()
		return f.transferAction(t, token, transfer.Request{
			Action: "submit", Kind: "dataset", Visibility: "private", Source: "local", Confirmed: true,
			Reason: "quota test", Name: "quota sample", Version: "v1",
			Files: []transfer.File{{Path: "input.bin", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}},
		}).ID
	}
	send := func(token string, id uint, code int) {
		t.Helper()
		url := fmt.Sprintf("%s?id=%d&file=0&offset=0", transferRoute, id)
		expectFileResponse(t, f.call("PUT", url, token, "application/octet-stream", bytes.NewReader(data), nil), code, nil)
	}
	deliver := func(token string, id uint) {
		t.Helper()
		f.transferAction(t, f.admin, transfer.Request{ID: id, Action: "approve"})
		f.transferAction(t, token, transfer.Request{ID: id, Action: "start"})
		send(token, id, 0)
		if done := f.transferAction(t, token, transfer.Request{ID: id, Action: "finish"}); done.State != "done" || done.Result == "" {
			t.Fatal("missing private dataset receipt")
		}
	}
	id := submit(a)
	denied := f.json("POST", transferRoute, f.admin, transfer.Request{ID: id, Action: "approve"})
	if msg := expectFileResponse(t, denied, 7, nil); !strings.Contains(msg, "硬配额") {
		t.Fatalf("expected quota denial, got %q", msg)
	}
	send(a, id, 7)
	raw := f.call("GET", datasetScopeFiles("raw", "private", "retained"), a, "", nil, nil)
	if raw.Body.String() != "original" {
		t.Fatal("existing file damaged")
	}
	deliver(b, submit(b))
	for _, name := range []string{"one", "two"} {
		expectFileResponse(t, f.json("DELETE", endpoint("delete"), a, map[string]string{"path": name}), 0, nil)
	}
	waitProjectUsage(t, scope, 2000000+uint32(owner), (1<<30)-uint64(len(data)))
	deliver(a, id)
}
