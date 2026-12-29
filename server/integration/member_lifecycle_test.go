package integration

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/google/uuid"
)

func (f fileFixture) testMemberLifecycle(t *testing.T) {
	login := f.memberLogin(t)
	id, owner := login(1)
	otherID, other := login(2)
	var base instance.Instance
	if err := f.db.First(&base, f.id).Error; err != nil {
		t.Fatal(err)
	}
	row := instance.Instance{UserId: ptr(int64(id)), NodeId: base.NodeId, Name: ptr("retained"), ContainerName: ptr("medai-tianqi-retained-" + uuid.NewString()), ContainerStatus: ptr("exited")}
	if err := f.db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(f.dir), *row.ContainerName)
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "A.py"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := service.RegisterWorkDirectories(context.Background()); err != nil {
		t.Fatal(err)
	}
	daemon := httptest.NewServer(&admissionDaemon{states: map[string]string{"member": "running"}})
	defer daemon.Close()
	node := computenode.ComputeNode{UseTls: ptr(false), DockerAddress: ptr(strings.Replace(daemon.URL, "http://", "tcp://", 1))}
	if err := f.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	active := instance.Instance{NodeId: ptr(int64(node.ID)), UserId: ptr(int64(id)), ContainerId: ptr("member"), ContainerStatus: ptr("running")}
	foreign := instance.Instance{UserId: ptr(int64(otherID)), Name: ptr("confidential")}
	if err := f.db.Create(&[]*instance.Instance{&active, &foreign}).Error; err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"Container", "Instance"} {
		for _, action := range []string{"stop", "start", "restart"} {
			url := fmt.Sprintf("/instance/%s%s?ID=%d", action, suffix, active.ID)
			if msg := expectFileResponse(t, f.call("POST", url, other, "", nil, nil), 7, nil); msg != "没有权限" {
				t.Fatal(msg)
			}
			result := f.call("POST", url, owner, "", nil, nil)
			if action == "stop" {
				expectFileResponse(t, result, 0, nil)
			} else if msg := expectFileResponse(t, result, 7, nil); !strings.Contains(msg, "系统盘") {
				t.Fatal(msg)
			}
		}
	}
	// A declared disk size alone cannot authorize an unmigrated workspace.
	if err := f.db.Model(&active).Updates(instance.Instance{ProvisionedSpec: &instance.ResourceSpec{SystemDiskGb: 1}}).Error; err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"start", "restart"} {
		url := fmt.Sprintf("/instance/%sInstance?ID=%d", action, active.ID)
		if msg := expectFileResponse(t, f.call("POST", url, owner, "", nil, nil), 7, nil); !strings.Contains(msg, "运行身份") {
			t.Fatal(msg)
		}
	}
	single := fmt.Sprintf("/instance/deleteInstance?ID=%d", row.ID)
	batch := fmt.Sprintf("/instance/deleteInstanceByIds?IDs[]=%d", row.ID)
	expectFileResponse(t, f.call("DELETE", single, other, "", nil, nil), 7, nil)
	denied := f.call("DELETE", batch+fmt.Sprintf("&IDs[]=%d", foreign.ID), owner, "", nil, nil)
	if msg := expectFileResponse(t, denied, 7, nil); msg != "没有权限" {
		t.Fatal(msg)
	}
	audit := func(result *httptest.ResponseRecorder, outcome string, count int) {
		t.Helper()
		var page struct {
			List []struct {
				ActorID, OwnerID, InstanceID uint
				ActorKind, Result, Action    string
			}
		}
		url := "/hostSystem/audit?requestId=" + result.Header().Get("X-Request-ID")
		expectFileResponse(t, f.call("GET", url, f.admin, "", nil, nil), 0, &page)
		if len(page.List) != count {
			t.Fatalf("missing deletion events: %+v", page)
		}
		for _, event := range page.List {
			if event.ActorID != id || event.ActorKind != "member" || event.Result != outcome || event.Action != "instance.delete" ||
				event.OwnerID != map[uint]uint{row.ID: id, foreign.ID: otherID}[event.InstanceID] {
				t.Fatalf("incorrect event: %+v", event)
			}
		}
	}
	audit(denied, "denied", 2)
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/files/content?id=%d&path=A.py", row.ID), owner, "", nil, nil), 0, nil)
	ownDenied := f.call("DELETE", batch, owner, "", nil, nil)
	expectFileResponse(t, ownDenied, 7, nil)
	audit(ownDenied, "denied", 1)
	deleted := f.call("DELETE", single, owner, "", nil, nil)
	expectFileResponse(t, deleted, 0, nil)
	audit(deleted, "success", 1)
	expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", foreign.ID), other, "", nil, nil), 0, nil)
	for _, dir := range f.workDirectories(t, owner).Directories {
		if dir.Name == *row.Name && dir.IdleSince != nil && len(dir.Instances) == 0 {
			file := f.call("GET", workDirectoryFile(dir.ID, "content", "A.py"), owner, "", nil, nil)
			expectFileResponse(t, file, 0, nil)
			if strings.Contains(file.Body.String(), "hello") {
				return
			}
		}
	}
	t.Fatal("owner cannot read retained file from idle directory")
}

func (f fileFixture) testMemberCreation(t *testing.T) {
	t.Run("interrupted directory reuse", f.testInterruptedDirectoryReuse)
	owner, token := f.memberLogin(t)(3)
	body := map[string]any{"name": "member", "imageId": 99999, "nodeId": 99999}
	const create = "/instance/createInstance"
	for _, id := range []any{nil, "", " ", "bad/id", strings.Repeat("a", 65)} {
		if id != nil {
			body["creationRequestId"] = id
		}
		if msg := expectFileResponse(t, f.json("POST", create, token, body), 7, nil); !strings.Contains(msg, "请求标识") {
			t.Fatalf("invalid request ID %v: %s", id, msg)
		}
	}
	body["creationRequestId"] = "member-create"
	for _, key := range []string{"userId", "privileged", "devices", "dockerAddress", "mounts", "modelMounts", "containerId"} {
		body[key] = 42
		if msg := expectFileResponse(t, f.json("POST", create, token, body), 7, nil); !strings.Contains(msg, "参数") {
			t.Fatalf("%s: %s", key, msg)
		}
		delete(body, key)
	}
	body["modelVersionIds"] = []uint{812342}
	failed := f.json("POST", create, token, body)
	delete(body, "modelVersionIds")
	if msg := expectFileResponse(t, failed, 7, nil); !strings.Contains(msg, "镜像") {
		t.Fatal(msg)
	}

	checkAudit := func(request, result string) {
		t.Helper()
		var page struct {
			List []struct {
				ActorID, OwnerID uint
				Result           string
			}
		}
		expectFileResponse(t, f.call("GET", "/hostSystem/audit?action=instance.create&requestId="+request, f.admin, "", nil, nil), 0, &page)
		if len(page.List) != 1 || page.List[0].ActorID != owner || page.List[0].OwnerID != owner || page.List[0].Result != result {
			t.Fatal(page)
		}
	}
	checkAudit(failed.Header().Get("X-Request-ID"), "failure")
	node := computenode.ComputeNode{DockerAddress: ptr("unix:///var/run/docker.sock"), UseTls: ptr(false), IsOnShelf: ptr(true), Cpu: ptr(int64(4)), Memory: ptr(int64(8)), SystemDisk: ptr(int64(4))}
	image := imageregistry.ImageRegistry{Address: ptr("isolated"), IsOnShelf: ptr(true)}
	for _, r := range []any{&node, &image} {
		if err := f.db.Create(r).Error; err != nil {
			t.Fatal(err)
		}
	}
	body = map[string]any{"creationRequestId": "member-create", "imageId": image.ID, "nodeId": node.ID, "name": "member", "specMode": "custom", "customCpuCores": 1, "customMemoryGb": 1, "customSystemDiskGb": 1}
	reject := func(reason string) {
		t.Helper()
		if msg := expectFileResponse(t, f.json("POST", create, token, body), 7, nil); !strings.Contains(msg, reason) {
			t.Fatalf("wanted %s, got %s", reason, msg)
		}
	}
	hidden := imageregistry.ImageRegistry{Address: ptr("hidden"), IsOnShelf: ptr(false)}
	remote := computenode.ComputeNode{DockerAddress: ptr("tcp://remote.invalid:2376"), IsOnShelf: ptr(true)}
	for _, r := range []any{&hidden, &remote} {
		if err := f.db.Create(r).Error; err != nil {
			t.Fatal(err)
		}
	}
	body["imageId"] = hidden.ID
	reject("上架")
	body["imageId"] = image.ID
	body["nodeId"] = remote.ID
	reject("本地 Docker")
	body["nodeId"] = node.ID
	body["workDirectoryId"] = 999999
	unavailable := f.json("POST", create, token, body)
	if msg := expectFileResponse(t, unavailable, 7, nil); !strings.Contains(msg, "工作目录") {
		t.Fatal(msg)
	}
	f.checkDirectoryBinding(t, unavailable.Header().Get("X-Request-ID"), 999999, "denied")
	delete(body, "workDirectoryId")
	body["mountedDatasets"] = []string{"./public:legacy"}
	reject("数据集")
	delete(body, "mountedDatasets")
	expectFileResponse(t, f.json("PUT", "/instance/systemDisk", f.admin, map[string]any{"ownerId": owner, "limitGiB": 2}), 0, nil)
	limit := map[string]int{"instances": 2, "running": 2, "cpu": 2, "memoryGiB": 2, "gpu": 0}
	expectFileResponse(t, f.json("PUT", quotaURL, f.admin, map[string]any{"ownerId": owner, "limit": limit}), 0, nil)
	body["customCpuCores"] = 3
	denied := f.json("POST", create, token, body)
	if msg := expectFileResponse(t, denied, 7, nil); !strings.Contains(msg, "CPU") {
		t.Fatal(msg)
	}
	checkAudit(denied.Header().Get("X-Request-ID"), "denied")
	body["customCpuCores"] = 1
	var report struct {
		HasGPU   *bool
		Accounts []struct{ Available *struct{ GPU int } }
	}
	expectFileResponse(t, f.call("GET", quotaURL+"?mine=true", token, "", nil, nil), 0, &report)
	if report.HasGPU == nil || *report.HasGPU || len(report.Accounts) != 1 || report.Accounts[0].Available == nil || report.Accounts[0].Available.GPU != 0 {
		t.Fatal("CPU-only member should see no available GPU")
	}
	body["customGpuCount"] = 1
	reject("GPU")
	limit["gpu"] = 1
	expectFileResponse(t, f.json("PUT", quotaURL, f.admin, map[string]any{"ownerId": owner, "limit": limit}), 0, nil)
	reject("已验证的训练镜像")
	limit["gpu"] = 0
	expectFileResponse(t, f.json("PUT", quotaURL, f.admin, map[string]any{"ownerId": owner, "limit": limit}), 0, nil)
	delete(body, "customGpuCount")
	t.Setenv("MEDAI_NETWORK_SOCKET", "")
	reject("网络")
	if dirs := f.workDirectories(t, token).Directories; len(dirs) != 0 {
		t.Fatal("rejected creation left a directory")
	}
	var listing struct{ Total int }
	expectFileResponse(t, f.call("GET", "/instance/getInstanceList?page=1&pageSize=10", token, "", nil, nil), 0, &listing)
	if listing.Total != 0 {
		t.Fatal("rejected creation left an instance")
	}
}
