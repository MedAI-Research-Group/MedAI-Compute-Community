package integration

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	instanceService "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

const workDirectoryRoute = "/workDirectories"

type directoryView struct {
	instanceModel.WorkDirectory
	Reusable bool
	Instances []struct {
		ID     uint
		Status string
	}
}

type directoryOverview struct {
	Directories []directoryView
	DiskBytes   uint64
	Unmeasured  int
	Members     []instanceService.WorkDirectoryMember
}

func (f fileFixture) workDirectories(t *testing.T, token string) directoryOverview {
	t.Helper()
	var data directoryOverview
	expectFileResponse(t, f.call("GET", workDirectoryRoute+"/list", token, "", nil, nil), 0, &data)
	return data
}

func (f fileFixture) workDirectoryRecord(t *testing.T, name string) instanceModel.WorkDirectory {
	t.Helper()
	var dir instanceModel.WorkDirectory
	if err := f.db.Where("name = ?", name).First(&dir).Error; err != nil {
		t.Fatal(err)
	}
	return dir
}

func workDirectoryFile(id uint, action, name string) string {
	return fmt.Sprintf("%s/files/%s?id=%d&path=%s", workDirectoryRoute, action, id, url.QueryEscape(name))
}

func (f fileFixture) waitWorkDirectoryCopy(t *testing.T, id uint, status string) instanceModel.WorkDirectoryCopy {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		var records []instanceModel.WorkDirectoryCopy
		expectFileResponse(t, f.call("GET", workDirectoryRoute+"/copies", f.admin, "", nil, nil), 0, &records)
		for _, record := range records {
			if record.ID != id {
				continue
			}
			if record.Status == status {
				return record
			}
			if record.FinishedAt != nil {
				t.Fatalf("expected copy status %s, got %+v", status, record)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("copy %d did not reach status %s", id, status)
	return instanceModel.WorkDirectoryCopy{}
}

func (f fileFixture) testManagedWorkDirectories(t *testing.T) {
	ctx := context.Background()
	login := f.memberLogin(t)
	ownerID, owner := login(1)
	memberID, member := login(2)
	var fixture instanceModel.Instance
	if err := f.db.First(&fixture, f.id).Error; err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(f.dir)
	addLegacy := func(t *testing.T, name, status string, userID uint) (uint, string) {
		t.Helper()
		containerName := "medai-tianqi-legacy-" + uuid.NewString()
		path := filepath.Join(root, containerName)
		if err := os.MkdirAll(filepath.Join(path, "sub"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "sub", "result.txt"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, ".parameters"), []byte("hidden"), 0600); err != nil {
			t.Fatal(err)
		}
		row := instanceModel.Instance{
			Name: &name, NodeId: fixture.NodeId, UserId: ptr(int64(userID)), ContainerName: &containerName, ContainerStatus: &status,
		}
		if err := f.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row.ID, path
	}
	firstID, firstPath := addLegacy(t, "Issue 10 results", "exited", ownerID)
	secondID, secondPath := addLegacy(t, "Issue 10 running", "running", memberID)
	unassignedID, _ := addLegacy(t, "Issue 10 unassigned", "exited", 100_000)
	for range 2 {
		if err := instanceService.RegisterWorkDirectories(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, account := range []struct {
		token      string
		own, other uint
	}{{owner, firstID, secondID}, {member, secondID, firstID}} {
		var data struct {
			Instances instanceService.InstanceOverview
		}
		expectFileResponse(t, f.call("GET", "/system/hostMetrics", account.token, "", nil, nil), 0, &data)
		if data.Instances.TotalCount != 1 || len(data.Instances.Recent) != 1 || data.Instances.Recent[0].ID != account.own {
			t.Fatalf("wrong dashboard scope: %+v", data.Instances)
		}
		path := fmt.Sprintf("/instance/findInstance?ID=%d", account.other)
		expectFileResponse(t, f.call("GET", path, account.token, "", nil, nil), 7, nil)
	}
	overview := f.workDirectories(t, owner)
	if len(overview.Directories) != 1 || len(overview.Directories[0].Instances) != 1 ||
		overview.Directories[0].Instances[0].ID != firstID || overview.Directories[0].Instances[0].Status != "exited" ||
		len(overview.Members) != 0 || overview.Unmeasured != 1 {
		t.Fatalf("unexpected directory listing for member: %+v", overview)
	}
	first := overview.Directories[0].WorkDirectory
	f.checkMemberFiles(t, firstID, first.ID, ownerID, owner, member, first.Name)
	if data := f.workDirectories(t, member); len(data.Directories) != 1 || data.Directories[0].Instances[0].ID != secondID {
		t.Fatalf("member saw other directories: %+v", data)
	}
	adminOverview := f.workDirectories(t, f.admin)
	unassigned := f.workDirectoryRecord(t, "Issue 10 unassigned")
	if len(adminOverview.Directories) != 4 || unassigned.OwnerID != nil || len(adminOverview.Members) < 3 {
		t.Fatalf("legacy work directories were not registered exactly once: %+v", adminOverview)
	}

	preview := workDirectoryFile(first.ID, "content", "sub/result.txt")
	raw := workDirectoryFile(first.ID, "raw", "sub/result.txt") + "&download=true"
	var file struct{ Content string }
	expectFileResponse(t, f.call("GET", preview, owner, "", nil, nil), 0, &file)
	if file.Content != first.Name {
		t.Fatalf("unexpected preview of member results: %+v", file)
	}
	if download := f.call("GET", raw, owner, "", nil, nil); download.Code != http.StatusOK ||
		download.Body.String() != first.Name || !strings.HasPrefix(download.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("unexpected member download: %s", download.Body)
	}
	for _, route := range []string{preview, raw, workDirectoryFile(unassigned.ID, "list", "")} {
		expectFileResponse(t, f.call("GET", route, member, "", nil, nil), 7, nil)
	}
	expectFileResponse(t, f.call("GET", workDirectoryRoute+"/copies", owner, "", nil, nil), 7, nil)
	assign := map[string]any{"id": first.ID, "ownerId": memberID}
	copyRequest := map[string]any{"id": first.ID, "name": "Issue 10 copy"}
	deleteRequest := map[string]any{"id": first.ID, "name": first.Name, "ownerId": memberID, "confirm": true}
	expectFileResponse(t, f.json("PUT", workDirectoryRoute+"/owner", owner, assign), 7, nil)
	expectFileResponse(t, f.json("POST", workDirectoryRoute+"/copy", owner, copyRequest), 7, nil)
	expectFileResponse(t, f.json("DELETE", workDirectoryRoute+"/delete", owner, deleteRequest), 7, nil)
	expectFileResponse(t, f.json("POST", workDirectoryFile(first.ID, "mkdir", ""), owner, map[string]string{"path": "denied"}), 7, nil)
	expectFileResponse(t, f.json("PUT", workDirectoryRoute+"/owner", f.admin, assign), 0, nil)
	expectFileResponse(t, f.call("GET", preview, owner, "", nil, nil), 7, nil)
	expectFileResponse(t, f.call("GET", preview, member, "", nil, nil), 0, nil)
	for _, dir := range f.workDirectories(t, member).Directories {
		if dir.ID == first.ID && len(dir.Instances) != 0 {
			t.Fatalf("reassigned directory exposed previous owner's instance: %+v", dir.Instances)
		}
	}
	instanceFile := fmt.Sprintf("/instance/files/content?id=%d&path=sub/result.txt", firstID)
	for _, token := range []string{owner, member} {
		expectFileResponse(t, f.call("GET", instanceFile, token, "", nil, nil), 7, nil)
	}
	expectFileResponse(t, f.call("GET", instanceFile, f.admin, "", nil, nil), 0, nil)
	expectFileResponse(t, f.json("DELETE", workDirectoryRoute+"/delete", f.admin, deleteRequest), 7, nil)
	expectFileResponse(t, f.json("DELETE", "/hostSystem/files/delete", f.admin, map[string]string{"path": firstPath}), 7, nil)

	// A missing directory has a failed measurement, and a good result uses the same allocated-block count as the host tools.
	secondBackup := secondPath + ".backup"
	if err := os.Rename(secondPath, secondBackup); err != nil {
		t.Fatal(err)
	}
	if err := instanceService.ScanWorkDirectoryUsage(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(secondBackup, secondPath); err != nil {
		t.Fatal(err)
	}
	scope, err := filemanager.OpenWorkspace(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	usage, err := scope.Usage(ctx)
	scope.Close()
	if err != nil {
		t.Fatal(err)
	}
	overview = f.workDirectories(t, member)
	if len(overview.Directories) != 2 || overview.Unmeasured != 1 || overview.DiskBytes != usage.DiskBytes {
		t.Fatalf("member summary must include only measured, visible directories: %+v", overview)
	}
	for _, row := range overview.Directories {
		if row.MeasuredAt == nil || (row.ID == first.ID) != (row.DiskBytes != nil) {
			t.Fatalf("invalid measured or failed state: %+v", row)
		}
		if row.ID != first.ID && (row.MeasurementError != "目录或文件不存在" || row.LastSuccessAt != nil) {
			t.Fatal("missing directory must report a safe reason without a previous success")
		}
	}

	// A later failure must not erase a previously measured value or count it as zero.
	rescanFirst := func() instanceModel.WorkDirectory {
		t.Helper()
		if err := f.db.Model(&first).UpdateColumn("measured_at", time.Now().Add(-time.Hour)).Error; err != nil {
			t.Fatal(err)
		}
		if err := instanceService.ScanWorkDirectoryUsage(ctx); err != nil {
			t.Fatal(err)
		}
		return f.workDirectoryRecord(t, first.Name)
	}
	if err := os.Rename(firstPath, firstPath+".backup"); err != nil {
		t.Fatal(err)
	}
	stale := rescanFirst()
	if err := os.Rename(firstPath+".backup", firstPath); err != nil {
		t.Fatal(err)
	}
	if stale.DiskBytes == nil || *stale.DiskBytes != usage.DiskBytes || stale.MeasurementError != "目录或文件不存在" ||
		stale.LastSuccessAt == nil || !stale.MeasuredAt.After(*stale.LastSuccessAt) {
		t.Fatal("failed scan erased the last successful disk measurement")
	}
	if summary := f.workDirectories(t, member); summary.Unmeasured != 1 || summary.DiskBytes != usage.DiskBytes {
		t.Fatal("summary dropped the cached disk measurement")
	}
	recovered := rescanFirst()
	if recovered.DiskBytes == nil || *recovered.DiskBytes != usage.DiskBytes || recovered.MeasurementError != "" ||
		recovered.LastSuccessAt == nil || !recovered.MeasuredAt.Equal(*recovered.LastSuccessAt) {
		t.Fatal("restored directory did not recover")
	}

	for _, route := range []string{"/instance/deleteInstance", "/instance/deleteInstanceByIds"} {
		if _, err := utils.GetCasbin().AddPolicy("888", route, "DELETE"); err != nil {
			t.Fatal(err)
		}
	}
	singleDelete := fmt.Sprintf("/instance/deleteInstance?ID=%d", firstID)
	// A failed database detach keeps the old association and the original files.
	trigger := fmt.Sprintf("CREATE TRIGGER fail_directory_detach BEFORE UPDATE OF idle_since ON work_directories WHEN OLD.id = %d BEGIN SELECT RAISE(FAIL, 'cannot detach'); END", first.ID)
	if err := f.db.Exec(trigger).Error; err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.call("DELETE", singleDelete, f.admin, "", nil, nil), 7, nil)
	expectFileResponse(t, f.call("GET", instanceFile, f.admin, "", nil, nil), 0, nil)
	expectFileResponse(t, f.json("DELETE", workDirectoryRoute+"/delete", f.admin, deleteRequest), 7, nil)
	if err := f.db.Exec("DROP TRIGGER fail_directory_detach").Error; err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.call("DELETE", singleDelete, f.admin, "", nil, nil), 0, nil)
	batchDelete := fmt.Sprintf("/instance/deleteInstanceByIds?IDs%%5B%%5D=%d&IDs%%5B%%5D=%d", secondID, unassignedID)
	batch := f.call("DELETE", batchDelete+"&IDs[]=999999", f.admin, "", nil, nil)
	expectFileResponse(t, batch, 7, nil)
	var events struct {
		List []struct {
			InstanceID uint
			Result     string
		}
	}
	expectFileResponse(t, f.call("GET", "/hostSystem/audit?requestId="+batch.Header().Get("X-Request-ID"), f.admin, "", nil, nil), 0, &events)
	if len(events.List) != 3 {
		t.Fatalf("expected one event per target: %+v", events)
	}
	for _, event := range events.List {
		if (event.InstanceID == 999999 && event.Result != "failure") || (event.InstanceID != 999999 && event.Result != "success") {
			t.Fatalf("wrong outcome for batch target: %+v", event)
		}
	}
	expectFileResponse(t, f.call("DELETE", batchDelete, f.admin, "", nil, nil), 0, nil)
	overview = f.workDirectories(t, member)
	for _, row := range overview.Directories {
		if row.IdleSince == nil || len(row.Instances) != 0 {
			t.Fatalf("deleted instance still associated: %+v", row)
		}
	}
	expectFileResponse(t, f.call("GET", preview, member, "", nil, nil), 0, nil)
	if data, err := os.ReadFile(filepath.Join(secondPath, "sub", "result.txt")); err != nil || string(data) != "Issue 10 running" {
		t.Fatalf("batch deletion lost workspace data: %s, %v", data, err)
	}

	f.testWorkDirectoryCopies(t, first, firstPath, memberID, member, copyRequest, deleteRequest)

	t.Run("recover an unavailable legacy directory", func(t *testing.T) {
		const name = "Issue 10 temporarily unavailable"
		id, path := addLegacy(t, name, "exited", memberID)
		backup := path + ".backup"
		if err := os.Rename(path, backup); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("unavailable storage"), 0600); err != nil {
			t.Fatal(err)
		}
		_, goodPath := addLegacy(t, "Issue 10 available", "exited", memberID)
		if err := instanceService.RegisterWorkDirectories(ctx); err != nil {
			t.Fatal(err)
		}
		if usable := f.workDirectoryRecord(t, "Issue 10 available"); usable.Path != goodPath {
			t.Fatalf("did not register the accessible directory: %+v", usable)
		}
		endpoint := fmt.Sprintf("/instance/deleteInstance?ID=%d", id)
		expectFileResponse(t, f.call("DELETE", endpoint, f.admin, "", nil, nil), 7, nil)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(backup, path); err != nil {
			t.Fatal(err)
		}
		expectFileResponse(t, f.call("DELETE", endpoint, f.admin, "", nil, nil), 0, nil)
		directory := f.workDirectoryRecord(t, name)
		var preview struct{ Content string }
		expectFileResponse(t, f.call("GET", workDirectoryFile(directory.ID, "content", "sub/result.txt"), member, "", nil, nil), 0, &preview)
		if directory.IdleSince == nil || preview.Content != name {
			t.Fatalf("legacy work directory was stranded: %+v, %q", directory, preview.Content)
		}
	})
}

func (f fileFixture) testWorkDirectoryCopies(t *testing.T, first instanceModel.WorkDirectory, firstPath string, memberID uint, member string, copyRequest, deleteRequest map[string]any) {
	t.Helper()
	staging := filepath.Join(filepath.Dir(firstPath), ".medai-file-work-copy-"+uuid.NewString())
	if err := os.Mkdir(staging, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "partial"), []byte("interrupted"), 0600); err != nil {
		t.Fatal(err)
	}
	interrupted := instanceModel.WorkDirectoryCopy{
		SourceID: first.ID, SourceName: first.Name, DestinationName: "Issue 10 copy", DestinationPath: staging, Status: instanceModel.WorkCopyRunning,
	}
	if err := f.db.Create(&interrupted).Error; err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.json("DELETE", workDirectoryRoute+"/delete", f.admin, deleteRequest), 7, nil)
	if msg := expectFileResponse(t, f.json("POST", workDirectoryRoute+"/copy", f.admin, copyRequest), 7, nil); !strings.Contains(msg, "重新命名") {
		t.Fatalf("running copy failed to reserve its name: %s", msg)
	}
	instanceService.ProcessWorkDirectoryCopies()
	f.waitWorkDirectoryCopy(t, interrupted.ID, instanceModel.WorkCopyFailed)
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Fatalf("interrupted copy storage was not removed: %v", err)
	}

	fifo := filepath.Join(firstPath, "z-unreadable")
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	var job instanceModel.WorkDirectoryCopy
	expectFileResponse(t, f.json("POST", workDirectoryRoute+"/copy", f.admin, copyRequest), 0, &job)
	f.waitWorkDirectoryCopy(t, job.ID, instanceModel.WorkCopyFailed)
	if len(f.workDirectories(t, member).Directories) != 2 {
		t.Fatal("incomplete work directory appeared in the member listing")
	}
	var failed instanceModel.WorkDirectoryCopy
	if err := f.db.First(&failed, job.ID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(failed.DestinationPath); !os.IsNotExist(err) {
		t.Fatalf("failed copy storage was not removed: %v", err)
	}
	if err := os.Remove(fifo); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(firstPath, "sub", "result.txt"), filepath.Join(firstPath, "hardlink.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("sub/result.txt", filepath.Join(firstPath, "link.txt")); err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.json("POST", workDirectoryRoute+"/copy", f.admin, copyRequest), 0, &job)
	completed := f.waitWorkDirectoryCopy(t, job.ID, instanceModel.WorkCopyCompleted)
	copied := f.workDirectoryRecord(t, "Issue 10 copy")
	if completed.DestinationID == nil || *completed.DestinationID != copied.ID || completed.RequesterName == "" ||
		copied.OwnerID == nil || *copied.OwnerID != memberID || copied.IdleSince == nil {
		t.Fatalf("copy outcome or ownership incorrect: %+v, %+v", completed, copied)
	}
	expectFileResponse(t, f.json("POST", workDirectoryRoute+"/copy", f.admin, copyRequest), 7, nil)
	for _, name := range []string{"sub/result.txt", ".parameters"} {
		original, err := os.Stat(filepath.Join(firstPath, name))
		if err != nil {
			t.Fatal(err)
		}
		copyInfo, err := os.Stat(filepath.Join(copied.Path, name))
		if err != nil || os.SameFile(original, copyInfo) {
			t.Fatalf("copy is missing or shares the original file: %s, %v", name, err)
		}
	}
	link := f.call("GET", workDirectoryFile(copied.ID, "raw", "link.txt"), member, "", nil, nil)
	hardlink := f.call("GET", workDirectoryFile(copied.ID, "raw", "hardlink.txt"), member, "", nil, nil)
	if link.Body.String() != first.Name || hardlink.Body.String() != first.Name {
		t.Fatal("copy did not preserve link contents")
	}
	expectFileResponse(t, f.json("DELETE", workDirectoryRoute+"/delete", f.admin, map[string]any{"id": first.ID, "name": first.Name, "ownerId": memberID}), 7, nil)
	// Refuse a substituted root while retaining the directory record for the next attempt.
	backup := firstPath + ".backup"
	if err := os.Rename(firstPath, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(backup, firstPath); err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.json("DELETE", workDirectoryRoute+"/delete", f.admin, deleteRequest), 7, nil)
	if _, err := os.Stat(filepath.Join(backup, "sub", "result.txt")); err != nil {
		t.Fatal("retryable deletion changed source data", err)
	}
	if err := os.Remove(firstPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, firstPath); err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.json("DELETE", workDirectoryRoute+"/delete", f.admin, deleteRequest), 0, nil)
	if _, err := os.Stat(firstPath); !os.IsNotExist(err) {
		t.Fatalf("permanently deleted work directory is still present: %v", err)
	}
	overview := f.workDirectories(t, member)
	if len(overview.Directories) != 2 || overview.DiskBytes != 0 || overview.Unmeasured != 2 {
		t.Fatalf("deletion did not update visible usage and count: %+v", overview)
	}
	expectFileResponse(t, f.call("GET", workDirectoryFile(copied.ID, "content", "sub/result.txt"), member, "", nil, nil), 0, nil)
	var audits int64
	if err := f.db.Model(&system.SysOperationRecord{}).
		Where("path IN ?", []string{"/api/workDirectories/copy", "/api/workDirectories/delete"}).Count(&audits).Error; err != nil || audits < 3 {
		t.Fatalf("copy and cleanup operations were not audited: %d, %v", audits, err)
	}
}
