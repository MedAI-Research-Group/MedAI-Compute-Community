package integration

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/initialize"
	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
)

const datasetFiles = "/datasets/files/"

type zeroBytes struct{}

func (zeroBytes) Read(b []byte) (int, error) {
	clear(b)
	return len(b), nil
}

func (f fileFixture) testDatasetUploadLimit(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EVAL_DATASETS_ROOT", root)
	const limit = 100 << 20
	for _, test := range []struct {
		name   string
		size   int64
		status int
	}{
		{"fits.bin", limit, http.StatusOK},
		{"oversized.bin", limit + 1, http.StatusRequestEntityTooLarge},
	} {
		var framing bytes.Buffer
		form := multipart.NewWriter(&framing)
		if _, err := form.CreateFormFile("file", test.name); err != nil {
			t.Fatal(err)
		}
		headerSize := framing.Len()
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		header, trailer := framing.Bytes()[:headerSize], framing.Bytes()[headerSize:]
		body := io.MultiReader(bytes.NewReader(header), io.LimitReader(zeroBytes{}, test.size), bytes.NewReader(trailer))
		result := f.call("POST", datasetFiles+"upload", f.admin, form.FormDataContentType(), body, nil)
		if result.Code != test.status {
			t.Fatalf("file size %d: HTTP %d, %s", test.size, result.Code, result.Body.String())
		}
		file, err := os.Stat(filepath.Join(root, test.name))
		if test.status == http.StatusOK {
			if err != nil || file.Size() != test.size {
				t.Fatalf("accepted upload was not saved at the requested size: %v", err)
			}
		} else if !os.IsNotExist(err) {
			t.Fatalf("rejected upload left a destination file: %v", err)
		}
	}
}

type datasetNode struct {
	Name       string
	Path       string
	EntryCount int
	Truncated  bool
	Children   []datasetNode
}

func (f fileFixture) testDatasetFiles(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EVAL_DATASETS_ROOT", root)
	query := func(action, path string) string { return datasetFiles + action + "?path=" + url.QueryEscape(path) }
	change := func(method, action string, fields map[string]string) {
		t.Helper()
		expectFileResponse(t, f.json(method, datasetFiles+action, f.admin, fields), 0, nil)
	}
	change("POST", "mkdir", map[string]string{"path": "ECG"})
	change("POST", "mkdir", map[string]string{"path": "ECG/demo"})
	change("POST", "create", map[string]string{"path": "ECG/demo/notes.txt"})
	var payload bytes.Buffer
	multipartBody := multipart.NewWriter(&payload)
	file, err := multipartBody.CreateFormFile("file", "readme.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("dataset-upload-audit-fixture")); err != nil {
		t.Fatal(err)
	}
	if err := multipartBody.Close(); err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.call("POST", query("upload", "ECG/demo"), f.admin, multipartBody.FormDataContentType(), &payload, nil), 0, nil)
	read := func(path string) string {
		t.Helper()
		var data struct{ Content string }
		expectFileResponse(t, f.call("GET", query("content", path), f.admin, "", nil, nil), 0, &data)
		return data.Content
	}
	if got := read("ECG/demo/readme.txt"); got != "dataset-upload-audit-fixture" {
		t.Fatalf("unexpected preview %q", got)
	}
	change("PUT", "content", map[string]string{"path": "ECG/demo/readme.txt", "content": "dataset-save-audit-fixture"})
	change("POST", "rename", map[string]string{"path": "ECG/demo/readme.txt", "target": "ECG/demo/edited.txt"})
	raw := f.call("GET", query("raw", "ECG/demo/edited.txt"), f.admin, "", nil, nil)
	if raw.Code != 200 || raw.Body.String() != "dataset-save-audit-fixture" {
		t.Fatalf("unexpected raw response: %d %q", raw.Code, raw.Body)
	}
	attached := instanceModel.Instance{MountedDatasets: []string{"ECG/demo"}, ContainerStatus: ptr("exited")}
	if err := f.db.Create(&attached).Error; err != nil {
		t.Fatal(err)
	}
	rename := map[string]string{"path": "ECG", "target": "Renamed"}
	for _, test := range []struct {
		method, route string
		body          map[string]string
	}{
		{"POST", datasetFiles + "rename", rename},
		{"DELETE", datasetFiles + "delete", map[string]string{"path": "ECG/demo"}},
		{"POST", "/hostSystem/files/rename", map[string]string{"path": filepath.Join(root, "ECG"), "target": filepath.Join(root, "Renamed")}},
	} {
		message := expectFileResponse(t, f.json(test.method, test.route, f.admin, test.body), 7, nil)
		if message != "目录包含实例正在引用的数据集，不能移动或删除" {
			t.Fatalf("dataset move was denied for an unexpected reason: %q", message)
		}
	}
	if err := f.db.Delete(&attached).Error; err != nil {
		t.Fatal(err)
	}
	change("DELETE", "delete", map[string]string{"path": "ECG/demo"})
	var listing struct {
		Root    string
		Entries []struct{ Name string }
	}
	expectFileResponse(t, f.call("GET", query("list", "ECG"), f.admin, "", nil, nil), 0, &listing)
	if listing.Root != "/datasets" || len(listing.Entries) != 0 {
		t.Fatalf("unexpected dataset listing: %+v", listing)
	}

	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "sample.txt"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "ECG/outside")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ECG/.hidden", "ECG/.medai-file-staging"} {
		if err := os.Mkdir(filepath.Join(root, name), 0755); err != nil {
			t.Fatal(err)
		}
		expectFileResponse(t, f.call("GET", query("list", name), f.admin, "", nil, nil), 7, nil)
	}
	for _, path := range []string{outside + "/sample.txt", "../sample.txt", "ECG/outside/sample.txt"} {
		expectFileResponse(t, f.call("GET", query("content", path), f.admin, "", nil, nil), 7, nil)
		expectFileResponse(t, f.json("PUT", datasetFiles+"content", f.admin, map[string]string{"path": path, "content": "changed"}), 7, nil)
	}
	expectFileResponse(t, f.call("GET", query("list", "ECG")+"&showHidden=true", f.admin, "", nil, nil), 0, &listing)
	if len(listing.Entries) != 0 {
		t.Fatalf("hidden directories or symlinks were listed: %+v", listing)
	}
	original, err := os.ReadFile(filepath.Join(outside, "sample.txt"))
	if err != nil || string(original) != "outside" {
		t.Fatalf("dataset API modified the outside file: %q %v", original, err)
	}
	var audit []system.SysOperationRecord
	paths := []string{"/api" + datasetFiles + "content", "/api" + datasetFiles + "upload"}
	if err := f.db.Where("path IN ? AND method <> ?", paths, "GET").Find(&audit).Error; err != nil || len(audit) != 5 {
		t.Fatalf("expected audited saves and upload: %d %v", len(audit), err)
	}
	for _, record := range audit {
		if record.Body != "[文件内容已省略]" || record.Resp != "[文件内容已省略]" {
			t.Fatalf("dataset payload logged for %s", record.Path)
		}
	}

	operations := [][2]string{
		{"GET", "/datasets/tree"}, {"GET", datasetFiles + "list"}, {"GET", datasetFiles + "content"},
		{"GET", datasetFiles + "raw"}, {"PUT", datasetFiles + "content"}, {"POST", datasetFiles + "create"},
		{"POST", datasetFiles + "mkdir"}, {"POST", datasetFiles + "rename"}, {"POST", datasetFiles + "upload"},
		{"DELETE", datasetFiles + "delete"},
	}
	if _, err := utils.GetCasbin().AddPolicy("9002", "/datasets/tree", "GET"); err != nil {
		t.Fatal(err)
	}
	for _, role := range []uint{system.MedAIReadOnlyAuthority, system.MedAILegacyAuthority} {
		_, token := f.tokenFor(t, role)
		for _, op := range operations {
			msg := expectFileResponse(t, f.call(op[0], op[1], token, "", nil, nil), 7, nil)
			if msg != "没有权限" {
				t.Fatalf("role %d reached %s %s: %q", role, op[0], op[1], msg)
			}
		}
	}
	if err := initialize.EnsureMedAIReadOnlyRoles(); err != nil {
		t.Fatal(err)
	}
	if allowed, err := utils.GetCasbin().Enforce("9002", "/datasets/tree", "GET"); err != nil || allowed {
		t.Fatalf("stale dataset tree grant survived role reconciliation: %v %v", allowed, err)
	}
	t.Run("public and owner-scoped access", f.testScopedDatasetFiles)
}

func (f fileFixture) testDatasetTree(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EVAL_DATASETS_ROOT", root)
	for _, dir := range []string{"ECG/mimic", "Imaging/chest", ".hidden/secret", "ECG/.medai-file-staging"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("mimic", filepath.Join(root, "ECG", "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ECG/mimic/readme.txt"), []byte("Public fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	var nodes []datasetNode
	expectFileResponse(t, f.call("GET", "/datasets/tree", f.admin, "", nil, nil), 0, &nodes)
	if len(nodes) != 2 || nodes[0].Path != "ECG" || nodes[1].Path != "Imaging" {
		t.Fatalf("incorrect category tree: %+v", nodes)
	}
	if children := nodes[0].Children; len(children) != 1 || children[0].Path != "ECG/mimic" || children[0].Name != "mimic" || children[0].EntryCount != 1 {
		t.Fatalf("incorrect dataset tree: %+v", children)
	}

	var menus struct{ Menus []struct{ Name string } }
	expectFileResponse(t, f.call("POST", "/menu/getMenu", f.admin, "", nil, nil), 0, &menus)
	found := 0
	for _, menu := range menus.Menus {
		if menu.Name == "datasets" {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("wanted one admin dataset menu, got %d", found)
	}
	for _, role := range []uint{system.MedAIReadOnlyAuthority, system.MedAILegacyAuthority} {
		_, token := f.tokenFor(t, role)
		expectFileResponse(t, f.call("POST", "/menu/getMenu", token, "", nil, nil), 0, &menus)
		var names []string
		for _, menu := range menus.Menus {
			names = append(names, menu.Name)
		}
		expected := []string{"dashboard", "instance", "workDirectories", "datasets", "models"}
		if role == system.MedAIMemberAuthority {
			expected = append(expected, "transfers")
		}
		if !slices.Equal(names, expected) {
			t.Fatalf("role %d received unexpected menus: %v", role, names)
		}
	}

	t.Run("bound deep and wide dataset directories", func(t *testing.T) {
		boundedRoot := t.TempDir()
		t.Setenv("EVAL_DATASETS_ROOT", boundedRoot)
		if err := os.MkdirAll(filepath.Join(boundedRoot, "ECG/mimic/level3/level4/level5"), 0755); err != nil {
			t.Fatal(err)
		}
		for i := range 106 {
			dir := filepath.Join(boundedRoot, "Wide/files", fmt.Sprintf("p%03d", i))
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
		}
		var bounded []datasetNode
		expectFileResponse(t, f.call("GET", "/datasets/tree", f.admin, "", nil, nil), 0, &bounded)
		if len(bounded) != 2 || bounded[0].Path != "ECG" || bounded[1].Path != "Wide" {
			t.Fatalf("unexpected bounded root tree: %+v", bounded)
		}
		level3 := bounded[0].Children[0].Children[0]
		if level3.Path != "ECG/mimic/level3" || !level3.Truncated || len(level3.Children) != 0 {
			t.Fatalf("deep dataset nesting was not bounded at depth 3: %+v", level3)
		}
		filesNode := bounded[1].Children[0]
		if filesNode.Path != "Wide/files" || filesNode.EntryCount != 106 || !filesNode.Truncated || len(filesNode.Children) != 0 {
			t.Fatalf("wide shard directory was expanded unexpectedly: %+v", filesNode)
		}
		var page struct {
			Folders    []datasetNode
			NextOffset *int
		}
		browse := "/datasets/tree?browse=true&path="
		expectFileResponse(t, f.call("GET", browse+"Wide%2Ffiles", f.admin, "", nil, nil), 0, &page)
		if len(page.Folders) != 100 || page.NextOffset == nil {
			t.Fatalf("invalid first folder page: %d folders, next %v", len(page.Folders), page.NextOffset)
		}
		next := fmt.Sprintf("&offset=%d", *page.NextOffset)
		expectFileResponse(t, f.call("GET", browse+"Wide%2Ffiles"+next, f.admin, "", nil, nil), 0, &page)
		if len(page.Folders) != 6 || page.NextOffset != nil {
			t.Fatalf("invalid last folder page: %+v", page)
		}
		expectFileResponse(t, f.call("GET", browse+"ECG%2Fmimic%2Flevel3%2Flevel4", f.admin, "", nil, nil), 0, &page)
		if len(page.Folders) != 1 || page.Folders[0].Name != "level5" {
			t.Fatalf("deep folder is missing: %+v", page)
		}
	})
}
