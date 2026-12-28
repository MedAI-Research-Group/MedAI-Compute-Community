package integration

import (
	"fmt"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/product"
)

func (f fileFixture) testOwnerAdmission(t *testing.T) {
	owner, member := f.tokenFor(t, 9002)
	d := &admissionDaemon{states: map[string]string{"qa": "running", "qb": "exited", "qc": "exited"}, failures: map[string]bool{}, policies: map[string]string{}}
	daemon := httptest.NewServer(d)
	defer daemon.Close()
	ids := map[string]uint{}
	for _, name := range []string{"qa", "qb", "qc"} {
		node := computenode.ComputeNode{Cpu: ptr(int64(64)), Memory: ptr(int64(128)), UseTls: ptr(false), DockerAddress: ptr(strings.Replace(daemon.URL, "http://", "tcp://", 1)), IsOnShelf: ptr(true)}
		if err := f.db.Create(&node).Error; err != nil {
			t.Fatal(err)
		}
		inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(node.ID)), ContainerId: ptr(name), ContainerStatus: ptr("exited"), ProvisionedSpec: &model.ResourceSpec{CpuCores: 8, MemoryGb: 16}}
		if err := f.db.Create(&inst).Error; err != nil {
			t.Fatal(err)
		}
		ids[name] = inst.ID
	}
	call := func(op, name string) *httptest.ResponseRecorder {
		return f.call("POST", fmt.Sprintf("/instance/%sInstance?ID=%d", op, ids[name]), f.admin, "", nil, nil)
	}
	check := func(cpu, reserved, free int) {
		var data struct {
			Accounts []struct{ Used, Reserved, Available struct{ Instances, CPU int } }
		}
		expectFileResponse(t, f.call("GET", quotaURL, member, "", nil, nil), 0, &data)
		a := data.Accounts[0]
		if a.Used.Instances != 3 || a.Used.CPU != cpu || a.Reserved.CPU != reserved || a.Available.CPU != free {
			t.Fatal(a)
		}
	}
	check(8, 0, 8)
	d.failures["qb/start"] = true
	expectFileResponse(t, call("start", "qb"), 7, nil)
	check(8, 0, 8)
	delete(d.failures, "qb/start")
	responses := make(chan *httptest.ResponseRecorder, 2)
	for _, name := range []string{"qb", "qc"} {
		go func() { responses <- call("start", name) }()
	}
	x, y := <-responses, <-responses
	if strings.Contains(x.Body.String(), "个人") {
		x, y = y, x
	}
	expectFileResponse(t, x, 0, nil)
	if msg := expectFileResponse(t, y, 7, nil); !strings.Contains(msg, "个人") || !strings.Contains(msg, "运行") {
		t.Fatal(msg)
	}
	check(16, 0, 0)
	expectFileResponse(t, call("restart", "qa"), 0, nil)
	expectFileResponse(t, call("start", "qa"), 0, nil)
	d.failures["qa/json"] = true
	check(8, 8, 0)
	delete(d.failures, "qa/json")
	expectFileResponse(t, call("stop", "qa"), 0, nil)
	check(8, 0, 8)
	for _, dim := range []string{"cpu", "memoryGiB", "running"} {
		limit := map[string]int{"instances": 5, "running": 2, "cpu": 16, "memoryGiB": 32, "gpu": 0}
		limit[dim] = 0
		expectFileResponse(t, f.json("PUT", quotaURL, f.admin, map[string]any{"ownerId": owner, "limit": limit}), 0, nil)
		if msg := expectFileResponse(t, call("restart", "qa"), 7, nil); !strings.Contains(msg, "个人") || !strings.Contains(msg, "可用") {
			t.Fatal(msg)
		}
	}
	var audit struct {
		List []struct {
			ActorID, OwnerID uint
			Reason           string
		}
	}
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/hostSystem/audit?account=%d&action=instance.restart&result=denied", owner), f.admin, "", nil, nil), 0, &audit)
	if len(audit.List) != 3 || audit.List[0].ActorID != 1 || audit.List[0].OwnerID != owner || audit.List[0].Reason != "quota_exceeded" {
		t.Fatal(audit)
	}
	check(8, 0, 8)
}

func (f fileFixture) testQuotaCreation(t *testing.T) {
	owner, admin := f.tokenFor(t, 888)
	node := computenode.ComputeNode{Cpu: ptr(int64(64)), Memory: ptr(int64(128)), SystemDisk: ptr(int64(50)), IsOnShelf: ptr(true), DockerAddress: ptr("unix:///var/run/docker.sock")}
	image := imageregistry.ImageRegistry{IsOnShelf: ptr(true)}
	preset := product.ProductSpec{IsOnShelf: ptr(true), CpuCores: ptr(int64(4)), MemoryGb: ptr(int64(8)), SystemDiskGb: ptr(int64(1))}
	for _, v := range []any{&node, &image, &preset} {
		if err := f.db.Create(v).Error; err != nil {
			t.Fatal(err)
		}
	}
	var stopped uint
	for range 5 {
		inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(node.ID)), ContainerStatus: ptr("exited"), ProvisionedSpec: &model.ResourceSpec{SystemDiskGb: 1, CpuCores: 4, MemoryGb: 8}}
		if err := f.db.Create(&inst).Error; err != nil {
			t.Fatal(err)
		}
		stopped = inst.ID
	}
	for _, mode := range []string{"preset", "custom"} {
		body := map[string]any{"name": "quota", "nodeId": node.ID, "imageId": image.ID, "specMode": mode, "specId": preset.ID, "customCpuCores": 4, "customMemoryGb": 8, "customSystemDiskGb": 1}
		msg := expectFileResponse(t, f.json("POST", "/instance/createInstance", admin, body), 7, nil)
		if !strings.Contains(msg, "实例总数") || !strings.Contains(msg, "删除") {
			t.Fatal(msg)
		}
		query := "mode=custom&cpuCores=4&memoryGb=8&systemDiskGb=1"
		if mode == "preset" {
			query = fmt.Sprintf("specId=%d", preset.ID)
		}
		msg = expectFileResponse(t, f.call("GET", "/instance/getAvailableNodes?"+query, admin, "", nil, nil), 7, nil)
		if !strings.Contains(msg, "实例总数") {
			t.Fatal(msg)
		}
	}
	expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", stopped), admin, "", nil, nil), 0, nil)
	var report struct {
		Accounts []struct{ Available struct{ Instances int } }
	}
	expectFileResponse(t, f.call("GET", quotaURL+"?mine=true", admin, "", nil, nil), 0, &report)
	if len(report.Accounts) != 1 || report.Accounts[0].Available.Instances != 1 {
		t.Fatal(report)
	}
}

// Only called by the isolated real Docker provisioning fixture.
func (f fileFixture) testQuotaCreateRace(t *testing.T, preset, custom map[string]any) {
	owner, token := f.tokenFor(t, 888)
	limit := map[string]int{"instances": 1, "running": 1, "cpu": 16, "memoryGiB": 32, "gpu": 0}
	expectFileResponse(t, f.json("PUT", quotaURL, f.admin, map[string]any{"ownerId": owner, "limit": limit}), 0, nil)
	const create = "/instance/createInstance"
	type attempt struct {
		body     map[string]any
		response *httptest.ResponseRecorder
	}
	results := make(chan attempt, 2)
	for _, body := range []map[string]any{preset, custom} {
		body["creationRequestId"] = body["name"]
		go func() { results <- attempt{body, f.json("POST", create, token, body)} }()
	}
	winner, loser := <-results, <-results
	if strings.Contains(winner.response.Body.String(), "实例总数") {
		winner, loser = loser, winner
	}
	var created struct {
		ID            uint
		ContainerName string
	}
	expectFileResponse(t, winner.response, 0, &created)
	t.Cleanup(func() {
		if created.ContainerName != "" && exec.Command("docker", "inspect", created.ContainerName).Run() == nil {
			dockerOutput(t, "rm", "-f", created.ContainerName)
		}
	})
	if msg := expectFileResponse(t, loser.response, 7, nil); !strings.Contains(msg, "实例总数") {
		t.Fatal(msg)
	}
	if msg := expectFileResponse(t, f.json("POST", create, token, winner.body), 7, nil); !strings.Contains(msg, "重复") {
		t.Fatal(msg)
	}
	expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", created.ID), token, "", nil, nil), 0, nil)
}

const quotaURL = "/instance/computeQuota"

func (f fileFixture) testComputeQuota(t *testing.T) {
	owner, member := f.tokenFor(t, 9002)
	if err := f.db.Table("sys_users").Where("id = ?", owner).Update("nick_name", "测试成员").Error; err != nil {
		t.Fatal(err)
	}
	limits := map[string]int{"instances": 5, "running": 2, "cpu": 16, "memoryGiB": 32, "gpu": 0}
	save := func(id uint, limit any, token string, code int) {
		expectFileResponse(t, f.json("PUT", quotaURL, token, map[string]any{"ownerId": id, "limit": limit}), code, nil)
	}
	save(0, limits, member, 7)
	save(0, limits, f.admin, 0)
	save(owner, map[string]int{"cpu": 0}, f.admin, 7)
	read := func(cpu int, override bool) {
		var report struct {
			Accounts []struct {
				OwnerID          uint
				NickName         string
				Limit, Available struct{ CPU int }
				Override         bool
			}
		}
		expectFileResponse(t, f.call("GET", quotaURL+"?ownerId=1", member, "", nil, nil), 0, &report)
		if len(report.Accounts) != 1 || report.Accounts[0].OwnerID != owner || report.Accounts[0].Limit.CPU != cpu || report.Accounts[0].Available.CPU != cpu || report.Accounts[0].Override != override {
			t.Fatalf("unexpected quota: %+v", report)
		}
		if report.Accounts[0].NickName != "测试成员" {
			t.Fatalf("unexpected quota nickname: %q", report.Accounts[0].NickName)
		}
	}
	read(16, false)
	limits["cpu"] = 8
	save(owner, limits, f.admin, 0)
	read(8, true)
	save(owner, nil, f.admin, 0)
	read(16, false)
	var page struct {
		List []struct {
			ActorID, OwnerID uint
			Action, Target   string
		}
	}
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/hostSystem/audit?action=quota.update&account=%d&result=success", owner), f.admin, "", nil, nil), 0, &page)
	if len(page.List) != 2 || page.List[0].OwnerID != owner || page.List[0].ActorID != 1 || page.List[0].Target == page.List[1].Target {
		t.Fatal(page)
	}
	t.Run("owner admission", f.testOwnerAdmission)
	t.Run("creation and preview", f.testQuotaCreation)
}
