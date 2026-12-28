package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/google/uuid"
)

func (f fileFixture) json(method, endpoint, token string, body any) *httptest.ResponseRecorder {
	data, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	return f.call(method, endpoint, token, "application/json", bytes.NewReader(data), nil)
}

func (f fileFixture) change(method, route string, body any) *httptest.ResponseRecorder {
	return f.json(method, fmt.Sprintf("%s%s?id=%d", fileRoute, route, f.id), f.admin, body)
}

// Use the real exchange and session middleware for both resource owners.
func (f fileFixture) memberLogin(t *testing.T) func(int) (uint, string) {
	t.Helper()
	const secret = "disposable-resource-scope-test-secret"
	pulse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct{ Code, Sub string }
		if r.Header.Get("X-MedAI-SSO-Secret") != secret || json.NewDecoder(r.Body).Decode(&input) != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		for _, id := range []int{1, 2, 3} {
			sub := fmt.Sprintf("medai-pulse:user:%d", id)
			if r.URL.Path == "/report-scope" && input.Sub == sub {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"sub": sub, "workspace_id": 1, "subjects": []string{"medai-pulse:user:1"},
				})
				return
			}
			if (r.URL.Path == "/verify" && input.Code == fmt.Sprintf("%043d", id)) || (r.URL.Path == "/status" && input.Sub == sub) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"sub": sub, "user_id": id, "username": fmt.Sprintf("member%d", id), "name": sub,
					"compute_role": "member", "active": true, "session_version": 1,
					"workspace_id": 1, "direction_id": "fresh", "direction": "文本",
				})
				return
			}
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(pulse.Close)
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", pulse.URL+"/verify")
	t.Setenv("MEDAI_PULSE_SSO_SECRET", secret)
	return func(id int) (uint, string) {
		t.Helper()
		var login struct {
			User  system.SysUser
			Token string
		}
		expectFileResponse(t, f.json("POST", "/base/sso/exchange", "", map[string]string{"code": fmt.Sprintf("%043d", id)}), 0, &login)
		if login.User.AuthorityId != 9002 || login.User.ComputeRole != "member" || login.Token == "" {
			t.Fatal("missing member grant")
		}
		return login.User.ID, login.Token
	}
}

func (f fileFixture) tokenFor(t *testing.T, authority uint) (uint, string) {
	t.Helper()
	user := system.SysUser{Username: uuid.NewString(), AuthorityId: authority, UUID: uuid.New()}
	if err := f.db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	token, _, err := utils.LoginToken(&user)
	if err != nil {
		t.Fatal(err)
	}
	return user.ID, token
}

func (f fileFixture) testManage(t *testing.T) {
	var preview struct {
		Content, ModTime, PreviewKind, Preview string
		Binary, Truncated, Writable            bool
	}
	expectFileResponse(t, f.call("GET", f.query("content", "A.py"), f.admin, "", nil, nil), 0, &preview)
	if preview.Content != "print('hello')\n" || !preview.Writable || preview.Binary {
		t.Fatalf("unexpected text preview: %+v", preview)
	}
	const private = "print('scientific workspace audit redaction marker')\n"
	edit := map[string]string{"path": "A.py", "content": private, "expectedModTime": preview.ModTime}
	expectFileResponse(t, f.change("PUT", "content", edit), 0, &preview)
	edit["content"] = "stale write"
	conflict := f.change("PUT", "content", edit)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("stale write must conflict, got %d %s", conflict.Code, conflict.Body.String())
	}
	expectFileResponse(t, f.call("GET", f.query("content", "A.py"), f.admin, "", nil, nil), 0, &preview)
	if preview.Content != private {
		t.Fatalf("stale write changed the file: %+v", preview)
	}

	expectFileResponse(t, f.change("POST", "mkdir", map[string]string{"path": "created"}), 0, nil)
	expectFileResponse(t, f.change("POST", "create", map[string]string{"path": "created/empty.md"}), 0, nil)
	expectFileResponse(t, f.change("POST", "create", map[string]string{"path": "A.py"}), 7, nil)
	expectFileResponse(t, f.change("POST", "rename", map[string]string{"path": "A.py", "target": "b.md"}), 7, nil)
	expectFileResponse(t, f.change("POST", "rename", map[string]string{"path": "created", "target": "created/sub"}), 7, nil)
	expectFileResponse(t, f.change("POST", "rename", map[string]string{"path": "created/empty.md", "target": "note.md"}), 0, nil)
	expectFileResponse(t, f.call("GET", f.query("content", "note.md"), f.admin, "", nil, nil), 0, &preview)
	if preview.Content != "" || preview.PreviewKind != "markdown" {
		t.Fatalf("unexpected renamed file: %+v", preview)
	}
	expectFileResponse(t, f.change("DELETE", "delete", map[string]string{"path": "created"}), 0, nil)
	expectFileResponse(t, f.change("DELETE", "delete", map[string]string{"path": "."}), 7, nil)
	expectFileResponse(t, f.change("POST", "rename", map[string]string{"path": ".", "target": "root"}), 7, nil)

	rawBytes := []byte{'P', 0, 'N', 'G', 5, 6}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "C:\\temp\\fixture.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(rawBytes); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	send := func(parent string) *httptest.ResponseRecorder {
		return f.call("POST", f.query("upload", parent), f.admin, form.FormDataContentType(), bytes.NewReader(body.Bytes()), nil)
	}
	if msg := expectFileResponse(t, send(""), 7, nil); !strings.Contains(msg, "硬配额") {
		t.Fatal(msg)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "fixture.bin")); !os.IsNotExist(err) {
		t.Fatal("multipart upload published without a hard quota")
	}
	// Without a hard quota only existing outputs may be downloaded.
	if err := os.WriteFile(filepath.Join(f.dir, "fixture.bin"), rawBytes, 0600); err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, send("z-folder"), 7, nil)
	uploaded := send("")
	expectFileResponse(t, uploaded, 7, nil)
	var audit struct{ List []struct{ Target string } }
	event := f.call("GET", "/hostSystem/audit?requestId="+uploaded.Header().Get("X-Request-ID"), f.admin, "", nil, nil)
	expectFileResponse(t, event, 0, &audit)
	if len(audit.List) != 1 || strings.Count(audit.List[0].Target, "/") != 2 || strings.Contains(event.Body.String(), "fixture.bin") {
		t.Fatal("upload should identify the file by fingerprint", event.Body.String())
	}
	expectFileResponse(t, f.call("POST", f.query("upload", ""), f.admin, form.FormDataContentType(), bytes.NewReader(body.Bytes()), nil), 7, nil)
	expectFileResponse(t, f.call("GET", f.query("content", "fixture.bin"), f.admin, "", nil, nil), 0, &preview)
	if !preview.Binary || preview.Content != "" || preview.Writable {
		t.Fatalf("binary exposed as editable text: %+v", preview)
	}
	raw := f.call("GET", f.query("raw", "fixture.bin"), f.admin, "", nil, map[string]string{"Range": "bytes=1-3"})
	if raw.Code != http.StatusPartialContent || !bytes.Equal(raw.Body.Bytes(), rawBytes[1:4]) || raw.Header().Get("Content-Range") != "bytes 1-3/6" ||
		raw.Header().Get("X-Content-Type-Options") != "nosniff" || raw.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
		!strings.HasPrefix(raw.Header().Get("Content-Disposition"), "inline") {
		t.Fatalf("unexpected raw range response: %d %v %q", raw.Code, raw.Header(), raw.Body.Bytes())
	}
	download := f.call("GET", f.query("raw", "fixture.bin")+"&download=true", f.admin, "", nil, nil)
	if download.Code != http.StatusOK || !strings.HasPrefix(download.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("unexpected download response: %d %v", download.Code, download.Header())
	}
	expectFileResponse(t, f.change("DELETE", "delete", map[string]string{"path": "fixture.bin"}), 0, nil)
	expectFileResponse(t, f.call("GET", f.query("content", "fixture.bin"), f.admin, "", nil, nil), 7, nil)

	large := "HEAD\n" + strings.Repeat("中abcd\n", 300000) + "TAIL\n"
	if err := os.WriteFile(filepath.Join(f.dir, "large.log"), []byte(large), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"head", "tail"} {
		expectFileResponse(t, f.call("GET", f.query("content", "large.log")+"&preview="+mode, f.admin, "", nil, nil), 0, &preview)
		if preview.Binary || !preview.Truncated || preview.Writable || preview.Preview != mode || len(preview.Content) > 128<<10 ||
			(mode == "head" && !strings.HasPrefix(preview.Content, "HEAD\n")) || (mode == "tail" && !strings.HasSuffix(preview.Content, "TAIL\n")) {
			t.Fatalf("invalid %s preview: byte length %d, mode %q", mode, len(preview.Content), preview.Preview)
		}
	}
	expectFileResponse(t, f.change("PUT", "content", map[string]string{"path": "A.py", "content": strings.Repeat("a", (2<<20)+1)}), 7, nil)

	var records []system.SysOperationRecord
	if err := f.db.Where("path IN ?", []string{"/api/instance/files/content", "/api/instance/files/upload"}).Find(&records).Error; err != nil {
		t.Fatal(err)
	}
	if len(records) < 2 {
		t.Fatalf("expected audit trail for edits and uploads, got %d records", len(records))
	}
	for _, record := range records {
		if record.Body != "[文件内容已省略]" || strings.Contains(record.Resp, private) || strings.Contains(record.ErrorMessage, private) {
			t.Fatal("file content appeared in the audit trail")
		}
	}
}

func (f fileFixture) testIsolation(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("unrelated file"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"outside":          outside,
		"outside-relative": filepath.Join("..", "outside.txt"),
		"outside-dir":      filepath.Dir(outside),
		"inside":           "A.py",
	} {
		if err := os.Symlink(target, filepath.Join(f.dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"../outside.txt", "z-folder/../A.py", "/etc/hosts", "C:/data/file", "A.py\x00", "z-folder\\table.csv", "outside", "outside-relative", "outside-dir/outside.txt"} {
		expectFileResponse(t, f.call("GET", f.query("content", name), f.admin, "", nil, nil), 7, nil)
	}
	expectFileResponse(t, f.call("GET", f.query("content", "inside"), f.admin, "", nil, nil), 0, nil)
	for _, op := range []struct{ method, route string }{{"PUT", "content"}, {"POST", "rename"}, {"DELETE", "delete"}} {
		expectFileResponse(t, f.change(op.method, op.route, map[string]string{"path": "outside", "target": "new", "content": "modified"}), 7, nil)
	}
	got, err := os.ReadFile(outside)
	if err != nil || string(got) != "unrelated file" {
		t.Fatalf("external file changed: %q %v", got, err)
	}
	for _, authority := range []uint{system.MedAIReadOnlyAuthority, system.MedAILegacyAuthority} {
		userID, token := f.tokenFor(t, authority)
		for _, action := range []string{"list", "content", "raw"} {
			msg := expectFileResponse(t, f.call("GET", f.query(action, "A.py"), token, "", nil, nil), 7, nil)
			if msg != "没有权限" {
				t.Fatalf("authority %d read another workspace: %s", authority, msg)
			}
		}
		if err := f.db.Table("instance").Where("id = ?", f.id).Update("user_id", userID).Error; err != nil {
			t.Fatal(err)
		}
		expectFileResponse(t, f.call("GET", f.query("list", ""), f.admin, "", nil, nil), 0, nil)
		var directory instanceModel.WorkDirectory
		if err := f.db.Where("path = ?", f.dir).First(&directory).Error; err != nil {
			t.Fatal(err)
		}
		expectFileResponse(t, f.json("PUT", "/workDirectories/owner", f.admin, map[string]any{
			"id": directory.ID, "ownerId": userID,
		}), 0, nil)
		var listing struct{ Writable bool }
		expectFileResponse(t, f.call("GET", f.query("list", ""), token, "", nil, nil), 0, &listing)
		expectFileResponse(t, f.call("GET", f.query("content", "A.py"), token, "", nil, nil), 0, nil)
		raw := f.call("GET", f.query("raw", "A.py"), token, "", nil, nil)
		if raw.Code != http.StatusOK || listing.Writable || !strings.HasPrefix(raw.Body.String(), "print(") {
			t.Fatalf("incorrect own-workspace access for %d", authority)
		}
		for _, op := range []struct{ method, route string }{
			{"PUT", "content"}, {"POST", "create"}, {"POST", "mkdir"}, {"POST", "rename"}, {"POST", "upload"}, {"DELETE", "delete"},
		} {
			msg := expectFileResponse(t, f.json(op.method, f.query(op.route, "A.py"), token, map[string]string{"path": "A.py"}), 7, nil)
			if msg != "没有权限" {
				t.Fatalf("authority %d was allowed to reach %s %s", authority, op.method, op.route)
			}
		}
	}
}
