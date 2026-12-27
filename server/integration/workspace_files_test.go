package integration

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/initialize"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

const fileRoute = "/instance/files/"

func ptr[T any](value T) *T { return &value }

type fileFixture struct {
	router *gin.Engine
	db     *gorm.DB
	id     uint
	dir    string
	admin  string
}

func newFileFixture(t *testing.T) fileFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "compute.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	global.GVA_DB = db
	global.GVA_LOG = zap.NewNop()
	global.GVA_CONFIG.JWT.SigningKey = "workspace-files-test-signing-key"
	global.GVA_CONFIG.JWT.ExpiresTime = "2h"
	global.GVA_CONFIG.JWT.BufferTime = "10m"
	global.GVA_CONFIG.System.RouterPrefix = "/api"
	initialize.OtherInit()
	initialize.RegisterTables()
	admin := system.SysUser{Username: "workspace-admin", AuthorityId: 888, UUID: uuid.New()}
	node := computenode.ComputeNode{DockerAddress: ptr("unix:///var/run/docker.sock")}
	for _, record := range []any{&admin, &node, &[]system.SysBaseMenu{{Name: "dashboard"}, {Name: "instance"}}} {
		if err := db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	instance := instance.Instance{
		Name: ptr("Stopped workspace"), NodeId: ptr(int64(node.ID)), UserId: ptr(int64(admin.ID)),
		ContainerName: ptr("medai-tianqi-stopped-123"), ContainerStatus: ptr("exited"),
	}
	if err := db.Create(&instance).Error; err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	t.Setenv("EVAL_WORKSPACE_ROOT", root)
	dir := filepath.Join(root, *instance.ContainerName)
	if err := os.MkdirAll(filepath.Join(dir, "z-folder"), 0755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"A.py": "print('hello')\n", "b.md": "# Title\n", ".hidden": "hidden", "z-folder/table.csv": "loss,step\n0.1,20\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	router := initialize.Routers()
	if err := initialize.EnsureMedAIReadOnlyRoles(); err != nil {
		t.Fatal(err)
	}
	for _, api := range [][2]string{{"GET", "/instance/getInstanceList"}, {"POST", "/menu/getMenu"}, {"GET", "/system/hostMetrics"}} {
		if _, err := utils.GetCasbin().AddPolicy("888", api[1], api[0]); err != nil {
			t.Fatal(err)
		}
	}
	token, _, err := utils.LoginToken(&admin)
	if err != nil {
		t.Fatal(err)
	}
	return fileFixture{router, db, instance.ID, dir, token}
}

func (f fileFixture) call(method, endpoint, token, contentType string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "/api"+endpoint, body)
	request.Header.Set("X-Token", token)
	request.Header.Set("Content-Type", contentType)
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	f.router.ServeHTTP(recorder, request)
	return recorder
}

func (f fileFixture) query(route, path string) string {
	return fmt.Sprintf("%s%s?id=%d&path=%s", fileRoute, route, f.id, url.QueryEscape(path))
}

func expectFileResponse(t *testing.T, recorder *httptest.ResponseRecorder, code int, data any) string {
	t.Helper()
	var envelope struct {
		Code int
		Data json.RawMessage
		Msg  string
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); recorder.Code != 200 || err != nil || envelope.Code != code {
		t.Fatalf("wanted code %d, got HTTP %d code %d (decode error %v)", code, recorder.Code, envelope.Code, err)
	}
	if data != nil {
		if err := json.Unmarshal(envelope.Data, data); err != nil {
			t.Fatalf("invalid response data: %v", err)
		}
	}
	return envelope.Msg
}

func TestWorkspaceFiles(t *testing.T) {
	f := newFileFixture(t)
	t.Run("compute audit", f.testComputeAudit)
	t.Run("legacy activation", f.testLegacyWorkspaceActivation)
	t.Run("browse a stopped instance", f.testList)
	t.Run("preview, edit and manage files", f.testManage)
	t.Run("restrict paths and workspace ownership", f.testIsolation)
	t.Run("retain and manage work directories", f.testManagedWorkDirectories)
	t.Run("admin host files and menu isolation", f.testHostFilesAndRoles)
	t.Run("live host operations and dashboard metrics", f.testHostOperations)
	t.Run("dataset tree and admin menu", f.testDatasetTree)
	t.Run("dataset files, audit and role isolation", f.testDatasetFiles)
	t.Run("dataset library", f.testDatasetLibrary)
	t.Run("enforce the dataset file size without counting multipart framing", f.testDatasetUploadLimit)
	t.Run("compute release", f.testComputeAdmission)
	t.Run("concurrent admission", f.testConcurrentAdmission)
	t.Run("custom and preset node scheduling", f.testCustomInstanceScheduling)
	t.Run("dataset container provisioning", f.testDatasetProvisioning)
	t.Run("network policy", f.testNetworkPolicy)
	t.Run("administrator member container board", f.testMemberContainers)
	t.Run("personal workspace rejects changed ownership", f.testPersonalWorkspaceRejectsChangedOwnership)
	t.Run("system disk", f.testSystemDisk)
	t.Run("isolated Docker system disk", f.testDockerDisk)
	t.Run("container access", f.testContainerAccess)
	t.Run("environment", f.testEnvironment)
	t.Run("member creation", f.testMemberCreation)
	t.Run("member lifecycle", f.testMemberLifecycle)
	t.Run("compute quota", f.testComputeQuota)
	t.Run("storage quota", f.testStorageQuota)
	t.Run("idle reminders", f.testIdleReminder)
	t.Run("idle recovery", f.testIdleRecovery)
	t.Run("idle stop", f.testIdleStop)
	t.Run("idle Docker", f.testIdleDocker)
	t.Run("migration preview", f.testWorkspaceMigrationPreview)
}

func (f fileFixture) testList(t *testing.T) {
	var listing struct {
		Root, Path, Parent string
		Writable           bool
		Entries            []struct {
			Name, Path, PreviewKind, MimeType string
			IsDir                             bool
		}
	}
	for _, test := range []struct {
		path, hidden, parent string
		entries              []string
	}{
		{"", "false", "", []string{"z-folder", "A.py", "b.md"}},
		{".", "true", "", []string{"z-folder", ".hidden", "A.py", "b.md"}},
		{"z-folder/", "false", "", []string{"table.csv"}},
	} {
		listing.Entries = nil
		endpoint := f.query("list", test.path) + "&showHidden=" + test.hidden
		expectFileResponse(t, f.call("GET", endpoint, f.admin, "", nil, nil), 0, &listing)
		var names []string
		for _, entry := range listing.Entries {
			names = append(names, entry.Name)
			if entry.Name == "b.md" && entry.PreviewKind != "markdown" {
				t.Errorf("expected Markdown preview, got %q", entry.PreviewKind)
			}
		}
		if listing.Root != "/data" || !listing.Writable || listing.Parent != test.parent || !slices.Equal(names, test.entries) {
			t.Fatalf("unexpected listing for %q: %+v", test.path, listing)
		}
		if test.path == "z-folder/" && (listing.Path != "z-folder" || listing.Entries[0].Path != "z-folder/table.csv" || listing.Entries[0].PreviewKind != "table") {
			t.Fatalf("unexpected subdirectory listing: %+v", listing)
		}
	}
	var instances struct {
		List []struct{ HasWorkspace bool }
	}
	expectFileResponse(t, f.call("GET", "/instance/getInstanceList?page=1&pageSize=10", f.admin, "", nil, nil), 0, &instances)
	if len(instances.List) != 1 || !instances.List[0].HasWorkspace {
		t.Fatal("stopped workspace was unavailable in the instance list")
	}
}
