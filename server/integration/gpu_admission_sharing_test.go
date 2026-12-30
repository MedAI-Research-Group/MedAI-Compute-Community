package integration

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
)

func contributorFixture(t *testing.T, count int) contentionFixture {
	t.Helper()
	f := newContentionFixture(t, count)

	for i, c := range f.proof.Cards {
		row := model.GPUOwnership{NodeID: f.node, UUID: c.UUID, Version: 1}
		if i >= 4 {
			row.OwnerID = f.members[0].owner
		}
		if err := f.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func TestGPUContributor(t *testing.T) {
	f := contributorFixture(t, 2)
	f.free(t, 4)
	a, b := f.members[0], f.members[1]
	for _, tc := range []struct {
		m    contender
		code int
	}{{a, 7}, {b, 0}} {
		body := map[string]any{"action": "preview", "instanceId": tc.m.id, "gpus": 1, "allowBorrow": true}
		var p struct{ Token string }
		expectFileResponse(t, f.json("POST", "/instance/switchSpec", tc.m.token, body), tc.code, &p)
		if tc.code == 0 {
			body["action"], body["token"] = "cancel", p.Token
			expectFileResponse(t, f.json("POST", "/instance/switchSpec", tc.m.token, body), 0, nil)
		}
	}
}

func TestGPUBorrowPreview(t *testing.T) {
	f := contributorFixture(t, 2)
	f.free(t, 2)
	a, b := f.members[0], f.members[1]
	contribute := func(i int) {
		if err := f.db.Model(&model.GPUOwnership{}).Where("node_id=? AND uuid=?", f.node, f.proof.Cards[i].UUID).Update("owner_id", a.owner).Error; err != nil {
			t.Fatal(err)
		}
	}
	contribute(0)
	var out struct {
		Token                    string
		PublicGPUs, BorrowedGPUs int
	}
	body := map[string]any{"action": "preview", "instanceId": b.id, "gpus": 1, "allowBorrow": true}
	call := func(code int) {
		t.Helper()
		expectFileResponse(t, f.json("POST", "/instance/switchSpec", b.token, body), code, &out)
	}
	call(0)
	if out.PublicGPUs != 1 || out.BorrowedGPUs != 0 {
		t.Fatalf("public card should win: %+v", out)
	}
	contribute(1)
	body["action"], body["token"] = "confirm", out.Token
	call(7)
	body["action"] = "preview"
	delete(body, "allowBorrow")
	call(7)
	body["allowBorrow"] = true
	call(0)
	if out.BorrowedGPUs != 1 || out.PublicGPUs != 0 {
		t.Fatalf("expected one borrowed card: %+v", out)
	}
	body["action"], body["token"] = "cancel", out.Token
	call(0)
}

func TestGPUHoldCapacity(t *testing.T) {
	f := contributorFixture(t, 2)
	f.free(t, 8)
	a, b := f.members[0], f.members[1]
	for i, state := range map[int]string{4: "held", 5: "pending"} {
		h := model.GPURecall{NodeID: f.node, UUID: f.proof.Cards[i].UUID, OwnerID: a.owner, Status: state, ExpiresAt: ptr(time.Now().Add(time.Hour))}
		if err := f.db.Create(&h).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.Where("node_id=? AND uuid=?", f.node, f.proof.Cards[7].UUID).Delete(&model.GPUOwnership{}).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		m    contender
		want int
	}{{a, 2}, {b, 4}} {
		var report struct{ Capacity struct{ Available int } }
		expectFileResponse(t, f.call("GET", contentionPath, tc.m.token, "", nil, nil), 0, &report)
		if report.Capacity.Available != tc.want {
			t.Fatalf("member %d got %d available, want %d", tc.m.owner, report.Capacity.Available, tc.want)
		}
	}
	f.free(t, 5)
	for _, tc := range []struct {
		m    contender
		code int
	}{{a, 0}, {b, 0}} {
		body := map[string]any{"action": "preview", "instanceId": tc.m.id, "gpus": 1}
		var p struct{ Token string }
		expectFileResponse(t, f.json("POST", "/instance/switchSpec", tc.m.token, body), tc.code, &p)
		if tc.code == 0 {
			body["action"], body["token"] = "cancel", p.Token
			expectFileResponse(t, f.json("POST", "/instance/switchSpec", tc.m.token, body), 0, nil)
		}
	}
}

func TestGPUQueueSharing(t *testing.T) {
	f := contributorFixture(t, 3)
	a, b, c := f.members[0], f.members[1], f.members[2]
	if err := f.db.Model(&model.GPUOwnership{}).Where("node_id=? AND uuid=?", f.node, f.proof.Cards[0].UUID).Update("owner_id", a.owner).Error; err != nil {
		t.Fatal(err)
	}
	for _, m := range []contender{b, c} {
		expectFileResponse(t, f.json("POST", contentionPath, m.token, map[string]any{"action": "join", "requestId": "join", "instanceId": m.id, "gpus": 1, "allowBorrow": m == c}), 0, nil)
	}
	f.free(t, 1)
	f.at(t, time.Now().Add(2*time.Hour))
	f.request(t, b, "queued")
	f.request(t, c, "held")
}

func TestGPUPrivateBookings(t *testing.T) {
	f := contributorFixture(t, 3)
	a, b, c := f.members[0], f.members[1], f.members[2]
	f.free(t, 2)
	if err := f.db.Model(&model.GPUOwnership{}).Where("node_id=? AND uuid=?", f.node, f.proof.Cards[0].UUID).Update("owner_id", a.owner).Error; err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(time.Hour)
	for _, tc := range []struct {
		m    contender
		code int
	}{{a, 0}, {b, 0}, {c, 7}} {
		expectFileResponse(t, f.json("POST", contentionPath, tc.m.token, map[string]any{"action": "book", "requestId": "book", "instanceId": tc.m.id, "gpus": 1, "allowBorrow": true, "startsAt": start, "endsAt": start.Add(time.Hour)}), tc.code, nil)
	}
	f.at(t, start)
	f.request(t, a, "held")
	f.request(t, b, "held")
}

func TestGPUOwnerQuota(t *testing.T) {
	f := contributorFixture(t, 2)
	a, b := f.members[0], f.members[1]
	f.free(t, 8)
	q := model.ComputeQuota{OwnerID: a.owner, ComputeAmounts: model.ComputeAmounts{GPU: 1, CPU: 48, MemoryGiB: 96, Running: 4, Instances: 4}}
	if err := f.db.Save(&q).Error; err != nil {
		t.Fatal(err)
	}
	for i := range 4 {
		id := a.id
		if i > 0 {
			inst := model.Instance{UserId: ptr(int64(a.owner)), NodeId: ptr(int64(f.node)), ContainerId: ptr(fmt.Sprintf("additional%d", i)), ContainerStatus: ptr("exited"), WorkDirectoryID: ptr(uint(200 + i)), ProvisionedSpec: &model.ResourceSpec{SystemDiskGb: 20, CpuCores: 4, MemoryGb: 8}}
			if err := f.db.Create(&inst).Error; err != nil {
				t.Fatal(err)
			}
			id = inst.ID
		}
		body := map[string]any{"action": "preview", "instanceId": id, "gpus": 1}
		var p struct{ Token string }
		expectFileResponse(t, f.json("POST", "/instance/switchSpec", a.token, body), 0, &p)
		t.Cleanup(func() {
			body["action"], body["token"] = "cancel", p.Token
			expectFileResponse(t, f.json("POST", "/instance/switchSpec", a.token, body), 0, nil)
		})
	}
	for _, tc := range []struct {
		m    contender
		want int64
	}{{a, 4}, {b, 1}} {
		var data struct {
			Accounts []struct{ Limit model.ComputeAmounts }
		}
		expectFileResponse(t, f.call("GET", quotaURL, tc.m.token, "", nil, nil), 0, &data)
		if len(data.Accounts) != 1 || data.Accounts[0].Limit.GPU != tc.want {
			t.Fatal(data)
		}
	}
}

func TestGPUSeparateQueues(t *testing.T) {
	f := contributorFixture(t, 2)
	a, b := f.members[0], f.members[1]
	for _, m := range []contender{a, b} {
		expectFileResponse(t, f.json("POST", contentionPath, m.token, map[string]any{"action": "join", "requestId": "join", "instanceId": m.id, "gpus": 1}), 0, nil)
		if q := f.request(t, m, "queued"); q.Ahead != 0 || q.Position != 1 {
			t.Fatalf("unrelated cards counted ahead: %+v", q)
		}
	}
	f.free(t, 1)
	f.at(t, time.Now().Add(2*time.Hour))
	f.request(t, a, "queued")
	f.request(t, b, "held")
}

func TestGPUCreateBorrowPreview(t *testing.T) {
	f := contributorFixture(t, 1)
	f.free(t, 2)
	if err := f.db.Model(&model.GPUOwnership{}).Where("node_id=? AND uuid=?", f.node, f.proof.Cards[0].UUID).Update("owner_id", f.members[0].owner).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := utils.GetCasbin().AddPolicy("888", "/instance/getAvailableNodes", "GET"); err != nil {
		t.Fatal(err)
	}
	const path = "/instance/getAvailableNodes?mode=custom&cpuCores=4&memoryGb=8&gpuCount=2&allowBorrow=true"
	var nodes []struct {
		PublicGPUs, BorrowedGPUs int
		BorrowToken              string
	}
	expectFileResponse(t, f.call("GET", path, f.admin, "", nil, nil), 0, &nodes)
	if len(nodes) != 1 || nodes[0].BorrowedGPUs != 1 || nodes[0].PublicGPUs != 1 || nodes[0].BorrowToken == "" {
		t.Fatal(nodes)
	}
	if err := f.db.Model(&model.GPUOwnership{}).Where("node_id=? AND uuid=?", f.node, f.proof.Cards[1].UUID).Update("owner_id", f.members[0].owner).Error; err != nil {
		t.Fatal(err)
	}
	image := imageregistry.ImageRegistry{IsOnShelf: ptr(true), Address: ptr("sha256:" + strings.Repeat("a", 64))}
	if err := f.db.Create(&image).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := utils.GetCasbin().AddPolicy("888", "/instance/createInstance", "POST"); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"name": "borrow", "nodeId": f.node, "imageId": image.ID, "specMode": "custom", "customCpuCores": 4, "customMemoryGb": 8, "customGpuCount": 2, "allowBorrow": true, "borrowToken": nodes[0].BorrowToken}
	msg := expectFileResponse(t, f.json("POST", "/instance/createInstance", f.admin, body), 7, nil)
	if !strings.Contains(msg, "重新预览") {
		t.Fatal(msg)
	}
}

func TestGPUCandidateScope(t *testing.T) {
	f := contributorFixture(t, 1)
	f.free(t, 8)
	if err := f.db.Model(&model.GPUOwnership{}).Where("node_id=? AND owner_id>0", f.node).Update("owner_id", 1).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := utils.GetCasbin().AddPolicy("888", "/instance/getAvailableNodes", "GET"); err != nil {
		t.Fatal(err)
	}
	const path = "/instance/getAvailableNodes?mode=custom&cpuCores=4&memoryGb=8&allowBorrow=true&gpuCount="
	expectFileResponse(t, f.call("GET", path+"4", f.admin, "", nil, nil), 7, nil)
	var nodes []struct {
		ID                     uint
		GpuCount, AvailableGpu int
	}
	expectFileResponse(t, f.call("GET", path+"1", f.admin, "", nil, nil), 0, &nodes)
	if len(nodes) != 1 || nodes[0].ID != f.node || nodes[0].GpuCount != 4 || nodes[0].AvailableGpu != 4 {
		t.Fatal(nodes)
	}
}

func TestGPUTrainingScope(t *testing.T) {
	f := contributorFixture(t, 2)
	a, b := f.members[0], f.members[1]
	f.free(t, 8)
	start := time.Now().UTC().Add(time.Hour)
	expectFileResponse(t, f.json("POST", contentionPath, a.token, map[string]any{"action": "book", "requestId": "book", "instanceId": a.id, "gpus": 1, "startsAt": start, "endsAt": start.Add(time.Hour)}), 0, nil)
	var user system.SysUser
	if err := f.db.First(&user, b.owner).Error; err != nil {
		t.Fatal(err)
	}
	run := model.TrainingRun{OwnerID: b.owner, OwnerUUID: user.UUID.String(), SessionVersion: user.SessionVersion, InstanceID: b.id, NodeID: f.node, Run: "training-public", Status: "queued", Cards: 1}
	if err := f.db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	q := model.GPURequest{TrainingRunID: run.ID, OwnerID: b.owner, InstanceID: b.id, NodeID: f.node, Version: 1, GPUs: 1, AutoStart: true, AllowSwitch: true, Status: "queued", Reason: "等待公共卡"}
	if err := f.db.Create(&q).Error; err != nil {
		t.Fatal(err)
	}
	var rows []model.TrainingRun
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/training?ID=%d", b.id), b.token, "", nil, nil), 0, &rows)
	if len(rows) != 1 || rows[0].Queue == nil || rows[0].Queue.Reason != "等待公共卡" {
		if len(rows) == 1 {
			t.Fatal(rows[0].Queue)
		}
		t.Fatal(rows)
	}
}

func TestGPUManualPowerPreview(t *testing.T) {
	f := contributorFixture(t, 2)
	a, b := f.members[0], f.members[1]
	f.free(t, 2)
	if err := f.db.Save(&model.ComputeQuota{OwnerID: b.owner, ComputeAmounts: model.ComputeAmounts{GPU: 2, CPU: 24, MemoryGiB: 48, Running: 1, Instances: 1}}).Error; err != nil {
		t.Fatal(err)
	}
	var inst model.Instance
	if err := f.db.First(&inst, b.id).Error; err != nil {
		t.Fatal(err)
	}
	inst.ProvisionedSpec.GpuCount = 2
	if err := f.db.Save(&inst).Error; err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"start", "restart"} {
		path := fmt.Sprintf("/instance/%sContainer?ID=%d&allowBorrow=true", action, b.id)
		setOwner := func(j int, owner uint) {
			if err := f.db.Model(&model.GPUOwnership{}).Where("node_id=? AND uuid=?", f.node, f.proof.Cards[j].UUID).Update("owner_id", owner).Error; err != nil {
				t.Fatal(err)
			}
		}
		setOwner(0, a.owner)
		setOwner(1, 0)
		f.free(t, 1)
		var shortage struct{ GPUShortage bool }
		expectFileResponse(t, f.json("POST", path+"&preview=true", b.token, nil), 7, &shortage)
		if !shortage.GPUShortage {
			t.Fatal("power preview did not distinguish temporary GPU shortage")
		}
		f.free(t, 2)
		var plan struct {
			PublicGPUs, BorrowedGPUs int
			BorrowToken              string
		}
		expectFileResponse(t, f.json("POST", path+"&preview=true", b.token, nil), 0, &plan)
		if plan.PublicGPUs != 1 || plan.BorrowedGPUs != 1 || plan.BorrowToken == "" {
			t.Fatal(plan)
		}
		setOwner(1, a.owner)
		for _, token := range []string{plan.BorrowToken, ""} {
			msg := expectFileResponse(t, f.json("POST", path+"&borrowToken="+token, b.token, nil), 7, nil)
			if !strings.Contains(msg, "重新预览") {
				t.Fatal(msg)
			}
		}
	}
}

func TestGPUMixedPreview(t *testing.T) {
	f := contributorFixture(t, 2)
	a, b := f.members[0], f.members[1]
	f.free(t, 2)
	if err := f.db.Model(&model.GPUOwnership{}).Where("node_id=? AND uuid=?", f.node, f.proof.Cards[0].UUID).Update("owner_id", a.owner).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Save(&model.ComputeQuota{OwnerID: b.owner, ComputeAmounts: model.ComputeAmounts{GPU: 2, CPU: 24, MemoryGiB: 48, Running: 1, Instances: 1}}).Error; err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"action": "preview", "instanceId": b.id, "gpus": 2}
	const path = "/instance/switchSpec"
	expectFileResponse(t, f.json("POST", path, b.token, body), 7, nil)
	body["allowBorrow"] = true
	var p struct {
		Token                    string
		PublicGPUs, BorrowedGPUs int
	}
	expectFileResponse(t, f.json("POST", path, b.token, body), 0, &p)
	body["action"], body["token"] = "cancel", p.Token
	expectFileResponse(t, f.json("POST", path, b.token, body), 0, nil)
	if p.PublicGPUs != 1 || p.BorrowedGPUs != 1 {
		t.Fatal(p)
	}
}
