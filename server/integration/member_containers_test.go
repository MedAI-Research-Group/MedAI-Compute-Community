package integration

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/product"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	instanceService "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
)

func (f fileFixture) testMemberContainers(t *testing.T) {
	const endpoint = "/hostSystem/memberContainers"
	const dockerID = "board-fixture-running"
	status := "running"
	withDevice := true
	called := make(chan string, 3)
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			w.Header().Set("API-Version", "1.45")
			return
		}
		if strings.HasSuffix(r.URL.Path, "/json") {
			w.Header().Set("Content-Type", "application/json")
			state := status
			if strings.Contains(r.URL.Path, "board-fixture-stopped") {
				state = "exited"
			}
			if !withDevice {
				fmt.Fprintf(w, `{"Id":"board-fixture-running","State":{"Status":%q},"HostConfig":{}}`, state)
				return
			}
			fmt.Fprintf(w, `{"Id":"board-fixture-running","State":{"Status":%q},"HostConfig":{"DeviceRequests":[{"Driver":"nvidia","DeviceIDs":["0"]}]}}`, state)
			return
		}
		for _, action := range []string{"stop", "start", "restart"} {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/"+dockerID+"/"+action) {
				status = "running"
				if action == "stop" {
					status = "exited"
				}
				called <- action
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(daemon.Close)
	ownerID, memberToken := f.tokenFor(t, system.MedAIReadOnlyAuthority)
	_, legacyToken := f.tokenFor(t, system.MedAILegacyAuthority)
	if err := f.db.Model(&system.SysUser{}).Where("id = ?", ownerID).Updates(map[string]any{
		"nick_name": "成员甲", "username": "member-a",
	}).Error; err != nil {
		t.Fatal(err)
	}
	node := computenode.ComputeNode{
		Name: ptr("测试节点"), DockerAddress: ptr(strings.Replace(daemon.URL, "http://", "tcp://", 1)),
		UseTls: ptr(false), IsOnShelf: ptr(true), Cpu: ptr(int64(8)), Memory: ptr(int64(32)), GpuCount: ptr(int64(1)), GpuName: ptr("Test GPU"),
	}
	preset := product.ProductSpec{CpuCores: ptr(int64(4)), MemoryGb: ptr(int64(16)), GpuCount: ptr(int64(1))}
	for _, record := range []any{&node, &preset} {
		if err := f.db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	running := instance.Instance{
		Name: ptr("训练"), UserId: ptr(int64(ownerID)), NodeId: ptr(int64(node.ID)),
		ContainerId: ptr(dockerID), ContainerStatus: ptr("running"),
		ProvisionedSpec: &instance.ResourceSpec{CpuCores: 8, MemoryGb: 32, GpuCount: 1, GpuModel: "Test GPU"},
		GPUDeviceIDs:    []string{"0"},
	}
	stopped := instance.Instance{
		Name: ptr("旧实例"), NodeId: ptr(int64(node.ID)), SpecId: ptr(int64(preset.ID)),
		ContainerId: ptr("board-fixture-stopped"), ContainerStatus: ptr("exited"),
	}
	for _, record := range []*instance.Instance{&running, &stopped} {
		if err := f.db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	board := func() map[uint]instanceService.MemberContainer {
		t.Helper()
		var rows []instanceService.MemberContainer
		result := f.call("GET", endpoint, f.admin, "", nil, nil)
		expectFileResponse(t, result, 0, &rows)
		if result.Header().Get("Cache-Control") != "no-store" || strings.Contains(result.Body.String(), *node.DockerAddress) {
			t.Fatal("board cached private data or exposed the Docker endpoint")
		}
		byID := make(map[uint]instanceService.MemberContainer, len(rows))
		for _, row := range rows {
			byID[row.ID] = row
		}
		return byID
	}
	rows := board()
	active := rows[running.ID]
	if active.UserID != int64(ownerID) || active.Username != "member-a" || active.Nickname != "成员甲" || active.Node != "测试节点" ||
		!active.CanControl || active.Status != "running" || active.Usage != nil || active.Reservation == nil ||
		active.Reservation.CPUCores != 8 || active.Reservation.MemoryGiB != 32 || !slices.Equal(active.Reservation.GPUIds, []string{"0"}) {
		t.Fatalf("incorrect running instance: %+v", active)
	}
	legacy := rows[stopped.ID]
	if legacy.UserID != 0 || legacy.Status != "exited" || legacy.Usage != nil || legacy.Reservation == nil ||
		legacy.Reservation.CPUCores != 0 || legacy.Reservation.MemoryGiB != 0 || legacy.Reservation.GPUCount != 0 {
		t.Fatalf("incorrect stopped instance: %+v", legacy)
	}
	for _, token := range []string{memberToken, legacyToken} {
		if msg := expectFileResponse(t, f.call("GET", endpoint, token, "", nil, nil), 7, nil); msg != "没有权限" {
			t.Fatalf("member can reach the board: %s", msg)
		}
	}
	limit := map[string]int{"instances": 5, "running": 2, "cpu": 16, "memoryGiB": 32, "gpu": 1}
	saveQuota := func() {
		expectFileResponse(t, f.json("PUT", quotaURL, f.admin, map[string]any{"ownerId": ownerID, "limit": limit}), 0, nil)
	}
	saveQuota()
	for _, action := range []struct{ verb, status string }{{"stop", "exited"}, {"start", "running"}, {"restart", "running"}} {
		path := "/instance/" + action.verb + "Container"
		if _, err := utils.GetCasbin().AddPolicy("888", path, "POST"); err != nil {
			t.Fatal(err)
		}
		request := fmt.Sprintf("%s?ID=%d", path, running.ID)
		for _, token := range []string{memberToken, legacyToken} {
			expectFileResponse(t, f.call("POST", request, token, "", nil, nil), 7, nil)
		}
		if action.verb == "start" {
			limit["gpu"] = 0
			saveQuota()
			if msg := expectFileResponse(t, f.call("POST", request, f.admin, "", nil, nil), 7, nil); !strings.Contains(msg, "个人") || !strings.Contains(msg, "GPU") {
				t.Fatal(msg)
			}
			limit["gpu"] = 1
			saveQuota()
			// Remote index-only GPU registrations are ineligible even with quota.
			if msg := expectFileResponse(t, f.call("POST", request, f.admin, "", nil, nil), 7, nil); !strings.Contains(msg, "GPU") {
				t.Fatal(msg)
			}
			// Continue exercising the same delegated controls with a CPU-only fixture.
			withDevice = false
			running.GPUDeviceIDs = nil
			running.ProvisionedSpec.GpuCount = 0
			running.ProvisionedSpec.GpuModel = ""
			if err := f.db.Model(&running).Select("GPUDeviceIDs", "ProvisionedSpec").Updates(&running).Error; err != nil {
				t.Fatal(err)
			}
		}
		expectFileResponse(t, f.call("POST", request, f.admin, "", nil, nil), 0, nil)
		select {
		case actual := <-called:
			if actual != action.verb {
				t.Fatalf("wanted Docker %s, got %s", action.verb, actual)
			}
		default:
			t.Fatalf("did not perform Docker %s", action.verb)
		}
		rows = board()
		if action.verb == "stop" && (rows[running.ID].Reservation.GPUCount != 0 || len(rows[running.ID].Reservation.GPUIds) != 0) {
			t.Fatal("stopped GPU still reserved")
		}
		if rows[running.ID].Status != action.status || rows[stopped.ID].Status != "exited" {
			t.Fatalf("incorrect board state after %s", action.verb)
		}
	}
}
