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
	"github.com/google/uuid"
)

func TestTrainingCompletionAfterClaim(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, token := login(1)
	_, other := login(2)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var user system.SysUser
	must(f.db.First(&user, owner).Error)
	inst := model.Instance{UserId: ptr(int64(owner)), ContainerStatus: ptr("stopping")}
	must(f.db.Create(&inst).Error)
	now := time.Now()
	run := model.TrainingRun{Run: uuid.NewString(), InstanceID: inst.ID, OwnerID: owner, OwnerUUID: user.UUID.String(), SessionVersion: user.SessionVersion, StartedAt: &now, Claimed: true, Status: "success", Action: "stop", Notification: "feishu", Experiment: "private"}
	must(f.db.Create(&run).Error)
	for i := 0; i < 2; i++ {
		must(service.ReconcileTraining(context.Background()))
	}
	var rows []struct{ Status, ActionOutcome, Delivery, Result string }
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/training?ID=%d", inst.ID), token, "", nil, nil), 0, &rows)
	if len(rows) != 1 || rows[0].Status != "success" || rows[0].ActionOutcome != "unverified" || rows[0].Delivery != "local" || !strings.Contains(rows[0].Result, "未重试") {
		t.Fatal(rows)
	}
	var inbox struct{ Rows []model.Notice }
	expectFileResponse(t, f.call("GET", "/instance/notices", token, "", nil, nil), 0, &inbox)
	if len(inbox.Rows) != 1 || strings.Contains(inbox.Rows[0].Message, "private") || !strings.Contains(inbox.Rows[0].Message, "未确认") {
		t.Fatal(inbox)
	}
	link := fmt.Sprintf("/instance/training?result=%d", run.ID)
	expectFileResponse(t, f.call("GET", link, other, "", nil, nil), 7, nil)
	var detail struct {
		ID            uint
		ActionOutcome string
	}
	expectFileResponse(t, f.call("GET", link, token, "", nil, nil), 0, &detail)
	if detail.ID != run.ID || detail.ActionOutcome != "unverified" {
		t.Fatal(detail)
	}
}

// Short jobs and explicit interruptible timers use the same generation-bound
// shutdown plan. Exercise both orderings around its deadline.
func TestTrainingCompletionDeadline(t *testing.T) {
	for _, first := range []bool{true, false} {
		t.Run(fmt.Sprintf("timerFirst=%t", first), func(t *testing.T) {
			f := newFileFixture(t)
			owner, token := f.memberLogin(t)(1)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			var user system.SysUser
			must(f.db.First(&user, owner).Error)
			var stops atomic.Int32
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/_ping"):
					w.Header().Set("API-Version", "1.45")
				case strings.HasSuffix(r.URL.Path, "/containers/timer/json"):
					if stops.Load() != 0 {
						fmt.Fprint(w, `{"Id":"timer","State":{"Status":"exited"},"HostConfig":{}}`)
						return
					}
					fmt.Fprint(w, `{"Id":"timer","State":{"Status":"running","Running":true,"Pid":42,"StartedAt":"boot"},"HostConfig":{}}`)
				case strings.HasSuffix(r.URL.Path, "/exec/done/json"):
					fmt.Fprint(w, `{"ID":"done","ContainerID":"timer","Running":false,"ExitCode":42}`)
				case strings.HasSuffix(r.URL.Path, "/stop"):
					stops.Add(1)
					w.WriteHeader(204)
				default:
					t.Error(r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer daemon.Close()
			node := computenode.ComputeNode{UseTls: ptr(false), DockerAddress: ptr(strings.Replace(daemon.URL, "http://", "tcp://", 1))}
			must(f.db.Create(&node).Error)
			inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(node.ID)), ContainerId: ptr("timer"), ContainerStatus: ptr("running"), WorkDirectoryID: ptr(uint(123)), ProvisionedSpec: &model.ResourceSpec{CpuCores: 4, MemoryGb: 8}}
			must(f.db.Create(&inst).Error)
			ctx := context.Background()
			plan, err := service.CurrentShutdownPlan(ctx, inst.ID, owner, nil)
			must(err)
			at := time.Now().UTC().Add(-time.Second)
			plan.Status, plan.Interrupt, plan.Reminded, plan.At, plan.Revision = "pending", true, true, at, uuid.NewString()
			if !first {
				plan.Reason = "短任务已同意到点关机"
			}
			must(f.db.Create(&plan).Error)
			start := at.Add(-time.Hour)
			run := model.TrainingRun{Run: uuid.NewString(), OwnerID: owner, OwnerUUID: user.UUID.String(), SessionVersion: user.SessionVersion, InstanceID: inst.ID, NodeID: node.ID, DirectoryID: 123, Container: "timer", Boot: "boot", ExecID: "done", StartedAt: &start, Status: "running", Action: "stop", Minutes: 1, Notification: "local"}
			must(f.db.Create(&run).Error)
			timer := func() { must(service.RunShutdownPlans(ctx, func() time.Time { return at })) }
			if first {
				timer()
			}
			must(service.ReconcileTraining(ctx))
			timer()
			must(service.ReconcileTraining(ctx))
			timer()
			var result struct{ Status, ActionOutcome, Result string }
			expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/training?result=%d", run.ID), token, "", nil, nil), 0, &result)
			if stops.Load() != 1 {
				t.Fatal("stop count", stops.Load())
			}
			if first {
				if result.Status != "interrupted" || result.ActionOutcome != "retained" {
					t.Fatal(result)
				}
			} else if result.Status != "success" || result.ActionOutcome != "skipped" || !strings.Contains(result.Result, "关机计划") {
				t.Fatal(result)
			}
		})
	}
}
