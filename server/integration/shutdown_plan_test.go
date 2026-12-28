package integration

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

func TestShutdownPlan(t *testing.T) {
	t.Run("member", func(t *testing.T) { testShutdownPlan(t, false) })
	t.Run("admin", func(t *testing.T) { testShutdownPlan(t, true) })
}

func testShutdownPlan(t *testing.T, admin bool) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, token := login(1)
	if admin {
		owner, token = f.tokenFor(t, system.MedAIAdminAuthority)
	}
	_, other := login(2)
	var run, stops atomic.Int32
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.45")
		case strings.HasSuffix(r.URL.Path, "/json"):
			if stops.Load() > 0 {
				fmt.Fprint(w, `{"Id":"timer","State":{"Status":"exited"},"HostConfig":{}}`)
				return
			}
			fmt.Fprintf(w, `{"Id":"timer","State":{"Running":true,"Status":"running","Pid":42,"StartedAt":"boot%d"},"Path":"/bin/sleep","Args":["infinity"],"HostConfig":{}}`, run.Load())
		case strings.HasSuffix(r.URL.Path, "/stats"):
			fmt.Fprint(w, `{"cpu_stats":{"cpu_usage":{"total_usage":3000000}},"blkio_stats":{"io_service_bytes_recursive":[]}}`)
		case strings.HasSuffix(r.URL.Path, "/top"):
			fmt.Fprint(w, `{"Processes":[["42","1","sleep"],["43","42","python"]]}`)
		case strings.HasSuffix(r.URL.Path, "/stop"):
			stops.Add(1)
			w.WriteHeader(204)
		default:
			http.NotFound(w, r)
		}
	}))
	defer daemon.Close()
	node := computenode.ComputeNode{UseTls: ptr(false), DockerAddress: ptr(strings.Replace(daemon.URL, "http://", "tcp://", 1))}
	if err := f.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(node.ID)), ContainerId: ptr("timer"), ContainerStatus: ptr("running"), ProvisionedSpec: &model.ResourceSpec{CpuCores: 4, MemoryGb: 8}}
	if err := f.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	url := fmt.Sprintf("/instance/shutdownPlan?ID=%d", inst.ID)
	expectFileResponse(t, f.call("GET", url, f.admin, "", nil, nil), 7, nil)
	expectFileResponse(t, f.call("GET", url, other, "", nil, nil), 7, nil)
	var state struct {
		RunKey, Revision, Status string
		At                       time.Time
	}
	read := func() { expectFileResponse(t, f.call("GET", url, token, "", nil, nil), 0, &state) }
	read()
	at := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	write := func(force, cancel bool, code int) {
		body := map[string]any{"at": at, "runKey": state.RunKey, "revision": state.Revision, "interrupt": force, "cancel": cancel}
		expectFileResponse(t, f.json("POST", url, token, body), code, nil)
	}
	tick := func(now time.Time) {
		if err := service.RunShutdownPlans(context.Background(), func() time.Time { return now }); err != nil {
			t.Fatal(err)
		}
	}
	write(false, false, 0)
	write(true, false, 7)
	read()
	write(false, true, 0)
	tick(at)
	read()
	if state.Status != "cancelled" {
		t.Fatal(state)
	}
	write(false, false, 0)
	tick(at.Add(-time.Minute))
	tick(at)
	read()
	if state.Status != "pending" || !state.At.After(at) || stops.Load() != 0 {
		t.Fatal(state)
	}
	write(true, false, 0)
	run.Add(1)
	tick(at)
	write(true, false, 7)
	if stops.Load() != 0 {
		t.Fatal("stale plan stopped new run")
	}
	read()
	write(true, false, 0)
	read()
	if err := f.db.Model(&model.ShutdownPlan{}).Where("instance_id = ?", inst.ID).Update("hard_deadline", at).Error; err != nil {
		t.Fatal(err)
	}
	write(true, true, 7)
	write(false, false, 7)
	at = at.Add(time.Hour)
	write(true, false, 7)
	at = at.Add(-time.Hour)
	tick(at.Add(-time.Minute))
	tick(at)
	tick(at.Add(time.Hour))
	var messages []model.Notice
	if err := f.db.Where("owner_id = ? AND kind = ?", owner, "timer").Find(&messages).Error; err != nil || len(messages) < 5 {
		t.Fatal("missing reminders or results", messages, err)
	}
	if stops.Load() != 1 {
		t.Fatal("expected one confirmed stop", stops.Load())
	}
	if err := f.db.First(&inst, inst.ID).Error; err != nil || *inst.ContainerStatus != "exited" {
		t.Fatal(err, inst)
	}
}
