package integration

import (
	"bytes"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
)

func (f fileFixture) checkMemberFiles(t *testing.T, instanceID, dir, owner uint, a, b, original string) {
	f.id = instanceID
	for _, query := range []func(string, string) string{f.query, func(action, path string) string { return workDirectoryFile(dir, action, path) }} {
		const path = "sub/result.txt"
		var listing struct{ Writable bool }
		expectFileResponse(t, f.call("GET", query("list", ""), a, "", nil, nil), 0, &listing)
		if listing.Writable {
			t.Fatal("unmigrated workspace advertised as writable")
		}
		for _, action := range []string{"list", "content", "raw"} {
			expectFileResponse(t, f.call("GET", query(action, path), b, "", nil, nil), 7, nil)
		}
		edit := map[string]string{"path": path, "content": "sensitive sample"}
		if msg := expectFileResponse(t, f.json("PUT", query("content", ""), a, edit), 7, nil); !strings.Contains(msg, "硬配额") {
			t.Fatal(msg)
		}
		if msg := expectFileResponse(t, f.json("PUT", query("content", ""), b, edit), 7, nil); msg != "没有权限" {
			t.Fatal(msg)
		}
		for _, token := range []string{a, b} {
			expectFileResponse(t, f.json("DELETE", query("delete", ""), token, edit), 7, nil)
		}
		raw := f.call("GET", query("raw", path)+"&download=true", a, "", nil, nil)
		if raw.Body.String() != original {
			t.Fatal(raw.Body.String())
		}
		f.checkFileAudit(t, raw.Header().Get("X-Request-ID"), "file.download", owner, path, original)
	}
}

func (f fileFixture) checkFileAudit(t *testing.T, requestID, action string, owner uint, path, content string) {
	t.Helper()
	var data struct {
		List []struct {
			ActorID, OwnerID uint
			Action, Result   string
		}
	}
	res := f.call("GET", "/hostSystem/audit?requestId="+requestID, f.admin, "", nil, nil)
	expectFileResponse(t, res, 0, &data)
	if len(data.List) != 1 || data.List[0].ActorID != owner || data.List[0].OwnerID != owner || data.List[0].Action != action || data.List[0].Result != "success" || strings.Contains(res.Body.String(), path) || strings.Contains(res.Body.String(), content) {
		t.Fatal(res.Body.String())
	}
}

func (f fileFixture) assignedDirectory(t *testing.T, token string, id uint) uint {
	t.Helper()

	for _, d := range f.workDirectories(t, token).Directories {
		for _, inst := range d.Instances {
			if inst.ID == id {
				return d.ID
			}
		}
	}
	t.Fatal("missing assigned workspace")
	return 0
}

// Runs inside the disposable project-quota Docker fixture only.
func (f fileFixture) checkMemberWrites(t *testing.T, id, owner uint, name, token string) {
	f.id = id
	dir := f.assignedDirectory(t, token, id)
	_, other := f.memberLogin(t)(1)
	for _, endpoint := range []string{f.query("delete", ""), workDirectoryFile(dir, "delete", "")} {
		expectFileResponse(t, f.json("DELETE", endpoint, other, map[string]string{"path": "member-result"}), 7, nil)
	}
	var listing struct{ Writable bool }
	expectFileResponse(t, f.call("GET", f.query("list", ""), token, "", nil, nil), 0, &listing)
	if !listing.Writable {
		t.Fatal("personal workspace read-only")
	}
	upload := func(actor, filename, content string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, err := form.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		return f.call("POST", f.query("upload", ""), actor, form.FormDataContentType(), &body, nil)
	}
	const sample = "private test data"
	for _, actor := range []string{other, f.admin} {
		expectFileResponse(t, upload(actor, "sample.txt", sample), 7, nil)
	}
	up := upload(token, "sample.txt", sample)
	expectFileResponse(t, up, 0, nil)
	expectFileResponse(t, upload(token, "sample.txt", "overwrite"), 7, nil)
	expectFileResponse(t, f.json("POST", transferRoute, token, workspaceUpload(dir, "sample.txt", []byte("overwrite"))), 7, nil)
	f.checkFileAudit(t, up.Header().Get("X-Request-ID"), "file.upload", owner, "sample.txt", sample)
	f.checkWorkspaceTransfer(t, token, dir, []byte(sample))
	expectFileResponse(t, f.json("POST", f.query("mkdir", ""), token, map[string]string{"path": "results"}), 0, nil)
	for _, target := range []string{"../outside", "/data/escape", "results/../escape"} {
		expectFileResponse(t, f.json("POST", f.query("rename", ""), token, map[string]string{"path": "sample.txt", "target": target}), 7, nil)
	}
	const path = "results/sample.txt"
	expectFileResponse(t, f.json("POST", workDirectoryFile(dir, "rename", ""), token, map[string]string{"path": "sample.txt", "target": path}), 0, nil)
	dockerOutput(t, "exec", name, "sh", "-ec", `cd /data
 test "$(cat results/sample.txt)" = "private test data"
 test "$(stat -c %u:%g results/sample.txt)" = "$(id -u):$(id -g)"
 printf from-container >results/sample.txt
 touch -t 202401010000 results/sample.txt`)
	var preview struct {
		Content, ModTime string
		Writable         bool
	}
	expectFileResponse(t, f.call("GET", f.query("content", path), token, "", nil, nil), 0, &preview)
	if preview.Content != "from-container" || !preview.Writable || preview.ModTime == "" {
		t.Fatal(preview)
	}
	results := make(chan *httptest.ResponseRecorder, 2)
	for text, url := range map[string]string{"one": f.query("content", ""), "two": workDirectoryFile(dir, "content", "")} {
		go func() {
			results <- f.json("PUT", url, token, map[string]string{"path": path, "content": text, "expectedModTime": preview.ModTime})
		}()
	}
	a, b := <-results, <-results
	if a.Code == 409 {
		a, b = b, a
	}
	expectFileResponse(t, a, 0, nil)
	if b.Code != 409 {
		t.Fatal("lost concurrent edit", b.Body.String())
	}
	read := func() string {
		return f.call("GET", workDirectoryFile(dir, "raw", path)+"&download=true", token, "", nil, nil).Body.String()
	}
	kept := read()
	if kept != "one" && kept != "two" {
		t.Fatal(kept)
	}
	set := func(limit any) {
		expectFileResponse(t, f.json("PUT", "/instance/storageQuota", f.admin, map[string]any{"kind": "workspace", "ownerId": owner, "limitGiB": limit}), 0, nil)
	}
	set(2)
	dockerOutput(t, "exec", name, "python3", "-c", "import os; f=open('/data/fill','wb'); os.posix_fallocate(f.fileno(),0,1100<<20)")
	overflow := strings.Repeat("x", 65536)
	set(nil)
	edit := map[string]string{"path": path, "content": "after cleanup"}
	expectFileResponse(t, upload(token, "overflow", overflow), 7, nil)
	res := f.json("PUT", f.query("content", ""), token, edit)
	if msg := expectFileResponse(t, res, 7, nil); !strings.Contains(msg, "清理") {
		t.Fatal(msg)
	}
	if read() != kept {
		t.Fatal("quota rejection damaged original")
	}
	dockerOutput(t, "exec", name, "sh", "-ec", "test ! -e /data/overflow")
	del := f.json("DELETE", workDirectoryFile(dir, "delete", ""), token, map[string]string{"path": "fill"})
	expectFileResponse(t, del, 0, nil)
	f.checkFileAudit(t, del.Header().Get("X-Request-ID"), "file.delete", owner, "fill", sample)
	expectFileResponse(t, f.json("PUT", f.query("content", ""), token, edit), 0, nil)
	dockerOutput(t, "exec", name, "sh", "-ec", `test "$(cat /data/results/sample.txt)" = "after cleanup"; test "$(stat -c %u:%g /data/results/sample.txt)" = "$(id -u):$(id -g)"`)
}
