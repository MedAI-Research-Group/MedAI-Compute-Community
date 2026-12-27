package integration

import (
	"bytes"
	"errors"
	"fmt"
	"mime/multipart"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// Called only inside the disposable XFS runner. Direct allocations exercise
// kernel enforcement independently of the HTTP admission path.
func (f fileFixture) checkProjectDatasets(t *testing.T) {
	login := f.memberLogin(t)
	owner, a := login(1)
	_, b := login(2)
	endpoint := func(action string) string { return datasetScopeFiles(action, "private", "") }
	create := func(token, name string) {
		expectFileResponse(t, f.json("POST", endpoint("create"), token, map[string]string{"path": name}), 0, nil)
	}
	create(a, "retained")
	create(a, "one")
	create(a, "two")
	update := func(text string, code int) {
		expectFileResponse(t, f.json("PUT", endpoint("content"), a, map[string]string{"path": "retained", "content": text}), code, nil)
	}
	update("original", 0)
	path := filepath.Join(os.Getenv("EVAL_DATASETS_ROOT"), collectionDirectory, "private", fmt.Sprint(owner))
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
	update("must not replace", 7)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "overflow")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(make([]byte, 65536)); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.call("POST", endpoint("upload"), a, form.FormDataContentType(), &body, nil), 7, nil)
	if _, err := os.Stat(filepath.Join(path, "overflow")); !os.IsNotExist(err) {
		t.Fatal("failed upload published")
	}
	raw := f.call("GET", datasetScopeFiles("raw", "private", "retained"), a, "", nil, nil)
	if raw.Body.String() != "original" {
		t.Fatal("existing file damaged")
	}
	create(b, "independent")
	for _, name := range []string{"one", "two"} {
		expectFileResponse(t, f.json("DELETE", endpoint("delete"), a, map[string]string{"path": name}), 0, nil)
	}
	update("recovered", 0)
}
