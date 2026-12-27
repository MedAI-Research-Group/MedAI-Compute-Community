package integration

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/google/uuid"
)

func (f fileFixture) checkDirectoryBinding(t *testing.T, request string, id uint, result string) {
	t.Helper()
	var page struct {
		List []struct{ Target, Result string }
	}
	expectFileResponse(t, f.call("GET", "/hostSystem/audit?action=directory.bind&requestId="+request, f.admin, "", nil, nil), 0, &page)
	if len(page.List) != 1 || page.List[0].Target != fmt.Sprintf("directory/%d", id) || page.List[0].Result != result {
		t.Fatalf("directory binding audit: %+v", page)
	}
}

// Called only by the supported, isolated Docker + project quota fixture.
// The first image has already written member-result and been deleted.
func (f fileFixture) testReuseDirectory(t *testing.T, owner, peer string, node, id uint) {
	base := strings.TrimSpace(dockerOutput(t, "create", os.Getenv("MEDAI_TEST_SSH_DOCKER_IMAGE")))
	defer dockerOutput(t, "rm", "-v", base)
	seed := t.TempDir()
	if err := os.Chmod(seed, 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(seed+"/original", []byte("base"), 0644); err != nil {
		t.Fatal(err)
	}
	dockerOutput(t, "cp", seed, base+":/tmp/snapshot-source")
	image := func(change string) uint {
		tag := "medai/reuse:" + uuid.NewString()
		dockerOutput(t, "commit", "--change", change, base, tag)
		t.Cleanup(func() { dockerOutput(t, "image", "rm", tag) })
		row := imageregistry.ImageRegistry{Name: &tag, Address: &tag, IsOnShelf: ptr(true)}
		if err := f.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	good := image("LABEL experiment=resumed")
	broken := image(`ENTRYPOINT ["/missing-reuse-executable"]`)
	create := func(token string, image uint) *httptest.ResponseRecorder {
		return f.json("POST", "/instance/createInstance", token, map[string]any{
			"name": "resume-" + uuid.NewString()[:12], "creationRequestId": uuid.NewString(),
			"imageId": image, "nodeId": node, "workDirectoryId": id, "specMode": "custom",
			"customCpuCores": 1, "customMemoryGb": 1, "customSystemDiskGb": 1,
		})
	}
	check := func(instance uint, content string) {
		t.Helper()
		for _, dir := range f.workDirectories(t, owner).Directories {
			if dir.ID != id {
				continue
			}
			idle := instance == 0
			if dir.Reusable != idle || (dir.IdleSince != nil) != idle ||
				(idle && len(dir.Instances) != 0) || (!idle && (len(dir.Instances) != 1 || dir.Instances[0].ID != instance)) {
				t.Fatalf("unexpected association: %+v", dir)
			}
			var data struct{ Content string }
			expectFileResponse(t, f.call("GET", workDirectoryFile(id, "content", "member-result"), owner, "", nil, nil), 0, &data)
			if data.Content != content {
				t.Fatal("retained file changed")
			}
			return
		}
		t.Fatal("registered directory disappeared")
	}
	usage := func(instances int) uint64 {
		t.Helper()
		var quota struct {
			Accounts []struct{ Used, Reserved struct{ Instances int } }
		}
		expectFileResponse(t, f.call("GET", quotaURL, owner, "", nil, nil), 0, &quota)
		if len(quota.Accounts) != 1 || quota.Accounts[0].Used.Instances != instances || quota.Accounts[0].Reserved.Instances != 0 {
			t.Fatalf("incorrect reservations: %+v", quota)
		}
		var data struct {
			Accounts []struct {
				Workspace struct{ ActiveBytes, IdleBytes uint64 }
			}
		}
		expectFileResponse(t, f.call("GET", "/instance/storageQuota", owner, "", nil, nil), 0, &data)
		w := data.Accounts[0].Workspace
		if (w.ActiveBytes > 0) != (instances > 0) {
			t.Fatalf("incorrect storage breakdown: %+v", w)
		}
		return w.ActiveBytes + w.IdleBytes
	}
	check(0, "retained")
	before := usage(0)
	for _, dir := range f.workDirectories(t, peer).Directories {
		if dir.ID == id {
			t.Fatal("foreign directory visible")
		}
	}
	expectFileResponse(t, create(peer, good), 7, nil)
	failed := create(owner, broken)
	if msg := expectFileResponse(t, failed, 7, nil); !strings.Contains(msg, "启动容器失败") {
		t.Fatal(msg)
	}
	f.checkDirectoryBinding(t, failed.Header().Get("X-Request-ID"), id, "failure")
	check(0, "retained")
	if usage(0) != before {
		t.Fatal("failed creation changed usage")
	}
	results := make(chan *httptest.ResponseRecorder, 2)
	for i := 0; i < 2; i++ {
		go func() { results <- create(owner, good) }()
	}
	win, lose := <-results, <-results
	if strings.Contains(win.Body.String(), "占用") {
		win, lose = lose, win
	}
	var created struct {
		ID            uint
		ContainerName string
	}
	expectFileResponse(t, win, 0, &created)
	t.Cleanup(func() {
		if exec.Command("docker", "inspect", created.ContainerName).Run() == nil {
			dockerOutput(t, "rm", "-f", created.ContainerName)
		}
	})
	occupied := func(res *httptest.ResponseRecorder) {
		t.Helper()
		if msg := expectFileResponse(t, res, 7, nil); !strings.Contains(msg, "占用") {
			t.Fatal(msg)
		}
		f.checkDirectoryBinding(t, res.Header().Get("X-Request-ID"), id, "denied")
	}
	occupied(lose)
	f.checkDirectoryBinding(t, win.Header().Get("X-Request-ID"), id, "success")
	f.checkProvisionRestart(t, owner, created.ID, created.ContainerName, true)
	check(created.ID, "retained")
	rejectSnapshot := func(reason string) {
		t.Helper()
		res := f.call("POST", fmt.Sprintf("/instance/snapshots?ID=%d", created.ID), owner, "", nil, nil)
		if msg := expectFileResponse(t, res, 7, nil); !strings.Contains(msg, reason) {
			t.Fatal(msg)
		}
	}
	dockerOutput(t, "exec", created.ContainerName, "sh", "-ec", "ln -s /etc/passwd /tmp/unsupported")
	rejectSnapshot("不支持")
	dockerOutput(t, "exec", created.ContainerName, "sh", "-ec", "rm /tmp/unsupported /tmp/snapshot-source/original")
	rejectSnapshot("删除")
	if usage(1) != before {
		t.Fatal("reuse double-counted storage")
	}
	dockerOutput(t, "exec", created.ContainerName, "sh", "-ec", `test "$(cat /data/member-result)" = retained; printf resumed >>/data/member-result`)
	expectFileResponse(t, f.call("POST", fmt.Sprintf("/instance/stopInstance?ID=%d", created.ID), owner, "", nil, nil), 0, nil)
	occupied(create(owner, good))
	check(created.ID, "retainedresumed")
	expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", created.ID), owner, "", nil, nil), 0, nil)
	check(0, "retainedresumed")
}

// Rewind only the disposable fixture's publication transaction. Docker stays
// live throughout, including when only the lookup name is durable.
func (f fileFixture) checkProvisionRestart(t *testing.T, token string, id uint, name string, reused bool) {
	t.Helper()
	var row instance.Instance
	if err := f.db.First(&row, id).Error; err != nil {
		t.Fatal(err)
	}
	if row.WorkDirectoryID == nil || row.ContainerId == nil {
		t.Fatal("missing initial Docker binding")
	}
	started := func() string {
		return dockerOutput(t, "inspect", "-f", "{{.Id}} {{.State.StartedAt}} {{.State.Running}}", name)
	}
	before := started()
	change := map[string]any{"container_status": "creating"}
	if reused {
		if err := f.db.Model(&instance.WorkDirectory{}).Where("id = ?", *row.WorkDirectoryID).Update("idle_since", time.Now()).Error; err != nil {
			t.Fatal(err)
		}
	} else {
		change["work_directory_id"] = nil
		change["container_id"] = nil
	}
	if err := f.db.Model(&instance.Instance{}).Where("id = ?", id).Updates(change).Error; err != nil {
		t.Fatal(err)
	}
	if !reused {
		if err := f.db.Unscoped().Delete(&instance.WorkDirectory{}, *row.WorkDirectoryID).Error; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := service.RegisterWorkDirectories(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	var result struct{ ContainerStatus, ContainerId string }
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/findInstance?ID=%d", id), token, "", nil, nil), 0, &result)
	if result.ContainerStatus != "running" || result.ContainerId == "" || started() != before {
		t.Fatal("restart lost or interrupted a running task")
	}
	for _, dir := range f.workDirectories(t, token).Directories {
		if len(dir.Instances) == 1 && dir.Instances[0].ID == id && dir.IdleSince == nil && !dir.Reusable {
			return
		}
	}
	t.Fatal("running task has no exclusive workspace")
}

func (f fileFixture) testInterruptedDirectoryReuse(t *testing.T) {
	owner, token := f.memberLogin(t)(1)
	var fixture instance.Instance
	if err := f.db.First(&fixture, f.id).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	dir := instance.WorkDirectory{Name: "interrupted", OwnerID: &owner, NodeID: uint(*fixture.NodeId), RuntimeID: ptr(1000000 + int(owner)), IdleSince: &now, Path: f.dir + "-interrupted"}
	if err := f.db.Create(&dir).Error; err != nil {
		t.Fatal(err)
	}
	pending := instance.Instance{UserId: ptr(int64(owner)), NodeId: fixture.NodeId, WorkDirectoryID: &dir.ID, ContainerStatus: ptr("creating")}
	if err := f.db.Create(&pending).Error; err != nil {
		t.Fatal(err)
	}
	fresh := instance.Instance{UserId: pending.UserId, NodeId: pending.NodeId, ContainerStatus: ptr("creating"), ProvisionedSpec: &instance.ResourceSpec{CpuCores: 1, MemoryGb: 1}}
	if err := f.db.Create(&fresh).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.RegisterWorkDirectories(context.Background()); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Accounts []struct{ Reserved struct{ Instances int } }
	}
	expectFileResponse(t, f.call("GET", quotaURL, token, "", nil, nil), 0, &report)
	if len(report.Accounts) != 1 || report.Accounts[0].Reserved.Instances != 0 {
		t.Fatalf("pre-Docker reservations survived restart: %+v", report)
	}
	// A persisted Docker ID without a matching name cannot be trusted.
	unknown := instance.Instance{UserId: pending.UserId, NodeId: pending.NodeId, ContainerId: ptr("ambiguous"), ContainerStatus: ptr("creating"), ProvisionedSpec: fresh.ProvisionedSpec}
	if err := f.db.Create(&unknown).Error; err != nil {
		t.Fatal(err)
	}
	defer f.db.Delete(&unknown)
	if err := service.RegisterWorkDirectories(t.Context()); err == nil {
		t.Fatal("missing recovery diagnostic")
	}
	expectFileResponse(t, f.call("GET", quotaURL, token, "", nil, nil), 0, &report)
	var detail struct{ RecoveryReason string }
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/findInstance?ID=%d", unknown.ID), token, "", nil, nil), 0, &detail)
	if !strings.Contains(detail.RecoveryReason, "核实") {
		t.Fatal(detail)
	}
	if report.Accounts[0].Reserved.Instances != 1 {
		t.Fatal(report)
	}
	if msg := expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", unknown.ID), token, "", nil, nil), 7, nil); !strings.Contains(msg, "核实") {
		t.Fatal(msg)
	}
	for _, d := range f.workDirectories(t, token).Directories {
		if d.ID == dir.ID && len(d.Instances) == 0 && d.IdleSince != nil && !d.Reusable {
			return
		}
	}
	t.Fatal("interrupted reservation remains or missing storage was offered")
}
