package integration

import (
	"fmt"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/product"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
)

func (f fileFixture) testSystemDisk(t *testing.T) {
	const route = "/instance/systemDisk"
	id, member := f.tokenFor(t, system.MedAIReadOnlyAuthority)
	expectFileResponse(t, f.call("GET", route, member, "", nil, nil), 7, nil)
	save := func(owner uint, limit string) {
		body := fmt.Sprintf(`{"ownerId":%d,"limitGiB":%s}`, owner, limit)
		r := f.call("PUT", route, f.admin, "application/json", strings.NewReader(body), nil)
		expectFileResponse(t, r, 0, nil)
		var events struct {
			List []struct {
				OwnerID        uint
				Target, Result string
			}
		}
		expectFileResponse(t, f.call("GET", "/hostSystem/audit?action=quota.update&requestId="+r.Header().Get("X-Request-ID"), f.admin, "", nil, nil), 0, &events)
		if len(events.List) != 1 || events.List[0].OwnerID != owner || events.List[0].Result != "success" || !strings.HasPrefix(events.List[0].Target, fmt.Sprintf("storage/system-disk/%d/", owner)) {
			t.Fatal(events)
		}
	}
	rejected := f.json("PUT", route, member, map[string]any{"ownerId": id, "limitGiB": 10})
	expectFileResponse(t, rejected, 7, nil)
	var refused struct {
		List []struct {
			OwnerID uint
			Result  string
		}
	}
	expectFileResponse(t, f.call("GET", "/hostSystem/audit?action=quota.update&requestId="+rejected.Header().Get("X-Request-ID"), f.admin, "", nil, nil), 0, &refused)
	if len(refused.List) != 1 || refused.List[0].Result != "denied" || refused.List[0].OwnerID != id {
		t.Fatal(refused)
	}
	save(0, "40")
	save(id, "12")
	var report struct {
		DefaultGiB int64
		Accounts   []struct {
			OwnerID  uint
			LimitGiB int64
			Override bool
		}
	}
	check := func(limit int64, override bool) {
		expectFileResponse(t, f.call("GET", route, f.admin, "", nil, nil), 0, &report)
		for _, a := range report.Accounts {
			if a.OwnerID == id && a.LimitGiB == limit && a.Override == override && report.DefaultGiB == 40 {
				return
			}
		}
		t.Fatalf("unexpected system disk allowance: %+v", report)
	}
	check(12, true)
	save(id, "null")
	check(40, false)
	adminID, admin := f.tokenFor(t, system.MedAIAdminAuthority)
	save(adminID, "12")
	node := computenode.ComputeNode{DockerAddress: ptr("unix:///var/run/docker.sock"), IsOnShelf: ptr(true), Cpu: ptr(int64(8)), Memory: ptr(int64(16)), SystemDisk: ptr(int64(50))}
	image := imageregistry.ImageRegistry{IsOnShelf: ptr(true)}
	preset := product.ProductSpec{IsOnShelf: ptr(true), CpuCores: ptr(int64(1)), MemoryGb: ptr(int64(1)), SystemDiskGb: ptr(int64(5))}
	for _, record := range []any{&node, &image, &preset} {
		if err := f.db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	stopped := instance.Instance{UserId: ptr(int64(adminID)), NodeId: ptr(int64(node.ID)), ContainerStatus: ptr("exited"), SpecId: ptr(int64(preset.ID)), ProvisionedSpec: &instance.ResourceSpec{SystemDiskGb: 8}}
	if err := f.db.Create(&stopped).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := utils.GetCasbin().AddPolicy("888", "/instance/getAvailableNodes", "GET"); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"mode=custom&cpuCores=1&memoryGb=1&systemDiskGb=5", fmt.Sprintf("specId=%d", preset.ID)} {
		msg := expectFileResponse(t, f.call("GET", "/instance/getAvailableNodes?"+query, admin, "", nil, nil), 7, nil)
		if !strings.Contains(msg, "剩余 4 GiB") {
			t.Fatal(msg)
		}
	}
	for _, mode := range []string{"preset", "custom"} {
		body := map[string]any{"name": "disk", "imageId": image.ID, "nodeId": node.ID, "specMode": mode, "specId": preset.ID, "customCpuCores": 1, "customMemoryGb": 1, "customSystemDiskGb": 5}
		r := f.json("POST", "/instance/createInstance", admin, body)
		msg := expectFileResponse(t, r, 7, nil)
		var audit struct {
			List []struct{ Reason, Result string }
		}
		expectFileResponse(t, f.call("GET", "/hostSystem/audit?requestId="+r.Header().Get("X-Request-ID"), f.admin, "", nil, nil), 0, &audit)
		if len(audit.List) != 1 || audit.List[0].Reason != "quota_exceeded" || audit.List[0].Result != "denied" {
			t.Fatal(audit)
		}
		if !strings.Contains(msg, "剩余 4 GiB") {
			t.Fatal(msg)
		}
	}
	t.Setenv("MEDAI_SYSTEM_DISK_PROBE_IMAGE", "")
	if _, err := utils.GetCasbin().AddPolicy("888", "/instance/getInstanceDataSource", "GET"); err != nil {
		t.Fatal(err)
	}
	var preview struct {
		SystemDiskQuota []struct {
			Configured, Supported  bool
			LimitGiB, RemainingGiB int64
		}
	}
	expectFileResponse(t, f.call("GET", "/instance/getInstanceDataSource", admin, "", nil, nil), 0, &preview)
	if len(preview.SystemDiskQuota) != 1 || !preview.SystemDiskQuota[0].Configured || preview.SystemDiskQuota[0].Supported || preview.SystemDiskQuota[0].RemainingGiB != 4 || preview.SystemDiskQuota[0].LimitGiB != 12 {
		t.Fatalf("wrong personal preview: %+v", preview)
	}
	var status struct {
		Supported bool
		Reason    string
		Nodes     []struct {
			ID                       uint
			ReservedGiB, CapacityGiB int64
			UsedBytes                *int64
		}
	}
	expectFileResponse(t, f.call("GET", route, f.admin, "", nil, nil), 0, &status)
	if status.Supported || !strings.Contains(status.Reason, "MEDAI_SYSTEM_DISK_PROBE_IMAGE") {
		t.Fatalf("misreported quota capability: %+v", status)
	}
	found := false
	for _, n := range status.Nodes {
		if n.ID == node.ID && n.ReservedGiB == 8 && n.CapacityGiB == 50 && n.UsedBytes == nil {
			found = true
		}
	}
	if !found {
		t.Fatalf("unexpected node accounting: %+v", status)
	}
	for _, size := range []int{0, 4} {
		msg := expectFileResponse(t, f.json("POST", "/instance/createInstance", admin, map[string]any{"name": "disk", "imageId": image.ID, "nodeId": node.ID, "specMode": "custom", "customCpuCores": 1, "customMemoryGb": 1, "customSystemDiskGb": size}), 7, nil)
		if !strings.Contains(msg, "系统盘") {
			t.Fatal(msg)
		}
	}
	var audit struct {
		Events []struct {
			Actor   uint
			Message string
		}
	}
	expectFileResponse(t, f.call("GET", route, f.admin, "", nil, nil), 0, &audit)
	var modified, denied bool
	for _, e := range audit.Events {
		if strings.Contains(e.Message, "12 GiB") {
			modified = true
		}
		if e.Actor == adminID && strings.Contains(e.Message, "系统盘额度不足") {
			denied = true
		}
	}
	if !modified || !denied {
		t.Fatalf("missing disk events: policy=%v refusal=%v", modified, denied)
	}
	if _, err := utils.GetCasbin().AddPolicy("888", "/instance/startInstance", "POST"); err != nil {
		t.Fatal(err)
	}
	msg := expectFileResponse(t, f.call("POST", fmt.Sprintf("/instance/startInstance?ID=%d", stopped.ID), admin, "", nil, nil), 7, nil)
	if !strings.Contains(msg, "系统盘") {
		t.Fatal(msg)
	}
}
