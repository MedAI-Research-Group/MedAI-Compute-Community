package integration

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpustatus"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"gorm.io/gorm"
)

func demandFixture(t *testing.T, overrides ...func(http.ResponseWriter, *http.Request) bool) (contentionFixture, service.QueueInput) {
	t.Helper()
	const device = "GPU-12345678-aaaa-aaaa-aaaa-000000000000"
	overrides = append(overrides, func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			fmt.Fprint(w, `[{"Id":"fixture0"}]`)
		case strings.HasSuffix(r.URL.Path, "/containers/fixture0/json"):
			fmt.Fprint(w, `{"Id":"fixture0","Path":"sleep","Args":["infinity"],"State":{"Pid":42,"Status":"running","Running":true,"StartedAt":"boot"},"HostConfig":{"DeviceRequests":[{"Driver":"nvidia","DeviceIDs":["`+device+`"]}]}}`)
		default:
			return false
		}
		return true
	})
	f := newContentionFixture(t, 3, overrides...)
	f.free(t, 1)
	var inst model.Instance
	if err := f.db.First(&inst, f.members[0].id).Error; err != nil {
		t.Fatal(err)
	}
	inst.ContainerStatus = ptr("running")
	inst.ProvisionedSpec.GpuCount = 1
	inst.ProvisionedSpec.CpuCores = 12
	inst.ProvisionedSpec.MemoryGb = 24
	inst.GPUDeviceIDs = []string{device}
	if err := f.db.Save(&inst).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := service.SyncGPUAllocation(f.db, inst, now.Add(-time.Hour), "running"); err != nil {
		t.Fatal(err)
	}
	var a model.GPUAllocation
	if err := f.db.Where("instance_id = ?", inst.ID).First(&a).Error; err != nil {
		t.Fatal(err)
	}
	zero := 0.0
	var samples []model.GPUReading
	for i := 0; i <= 60; i++ {
		samples = append(samples, model.GPUReading{AllocationID: a.ID, At: now.Add(-time.Duration(i) * 30 * time.Second), Run: "boot", Utilization: &zero, Memory: &zero})
	}
	if err := f.db.Create(&samples).Error; err != nil {
		t.Fatal(err)
	}
	return f, service.QueueInput{Action: "join", RequestID: "demand", GPUs: 1, IdleCandidate: gpustatus.CandidateToken(a, "boot")}
}

func TestIdleDemandFreeFirst(t *testing.T) {
	f, in := demandFixture(t)
	f.free(t, 2)
	m := f.members[1]
	f.change(t, m, in, 0)
	f.change(t, m, in, 0)
	held := f.request(t, m, "held")
	if held.Deadline == nil {
		t.Fatal("missing claim deadline")
	}
	f.change(t, m, service.QueueInput{Action: "cancel", RequestID: "cancel", ID: held.ID, Version: held.Version}, 0)
	f.request(t, m, "cancelled")
}

func TestIdleDemandExpiredProof(t *testing.T) {
	for _, scenario := range []string{"free-first", "disabled", "wrong-attempt", "failed", "missing"} {
		t.Run(scenario, func(t *testing.T) {
			f, in := demandFixture(t)
			f.free(t, 2)
			t.Setenv("MEDAI_GPU_VERIFIER_SOCKET", "unused.sock")
			t.Setenv("MEDAI_GPU_AUTO_VERIFY", "true")
			c := &f.proof.Cards[0]
			c.PassedAt = time.Now().UTC().Add(-25 * time.Hour)
			c.ExpiresAt = c.PassedAt.Add(24 * time.Hour)
			switch scenario {
			case "disabled":
				t.Setenv("MEDAI_GPU_AUTO_VERIFY", "false")
			case "wrong-attempt":
				c.Attempt = "another-attempt"
			case "failed":
				c.Result = "failed"
			case "missing":
				f.proof.Cards = f.proof.Cards[1:]
			}
			writeGPUFixture(t, "", f.proof)
			m := f.members[1]
			if scenario != "free-first" {
				f.change(t, m, in, 7)
				return
			}
			f.change(t, m, in, 0)
			f.request(t, m, "held")
			checkDemandNotices(t, f.fileFixture, f.members[0].token, "idle", "归还", 0)
			var probes int64
			if err := f.db.Model(&model.GPUControlEvent{}).Count(&probes).Error; err != nil || probes != 0 {
				t.Fatal("free capacity must not trigger a probe", err)
			}
		})
	}
}

func TestAdminIdleDemand(t *testing.T) {
	f, in := demandFixture(t)
	first, target := f.members[1], f.members[2]
	owner, token := f.tokenFor(t, system.MedAIAdminAuthority)
	admin := contender{owner, target.id, token}
	if err := f.db.Model(&model.Instance{}).Where("id = ?", target.id).Update("user_id", owner).Error; err != nil {
		t.Fatal(err)
	}
	limit := model.ComputeQuota{OwnerID: owner, ComputeAmounts: model.ComputeAmounts{Instances: 1, Running: 1, CPU: 12, MemoryGiB: 24, GPU: 1}}
	if err := f.db.Save(&limit).Error; err != nil {
		t.Fatal(err)
	}
	// A fleet administrator cannot assign the request to another user or exceed their own quota.
	f.change(t, contender{owner, first.id, token}, in, 7)
	tooMany := in
	tooMany.GPUs = 2
	f.change(t, admin, tooMany, 7)
	f.change(t, first, in, 0)
	f.change(t, admin, in, 0)
	f.change(t, admin, in, 0)
	mine := func(status string, ahead int) model.GPURequest {
		t.Helper()
		var report struct{ Requests []model.GPURequest }
		expectFileResponse(t, f.call("GET", contentionPath, token, "", nil, nil), 0, &report)
		var own []model.GPURequest
		for _, r := range report.Requests {
			if r.Mine {
				own = append(own, r)
			}
		}
		if len(own) != 1 || own[0].InstanceID != target.id || own[0].Status != status || own[0].Ahead != ahead {
			t.Fatalf("unexpected admin position: %+v", report.Requests)
		}
		return own[0]
	}
	queued := mine("queued", 1)
	f.change(t, admin, service.QueueInput{Action: "prioritize", RequestID: "self", ID: queued.ID, Version: queued.Version, Reason: "self"}, 7)
	f.free(t, 2)
	f.tick(t)
	held := f.request(t, first, "held")
	// The earlier member now holds the slot and no longer counts as waiting.
	if next := mine("queued", 0); next.Position != 1 || next.HeldAt != nil {
		t.Fatal("administrator must wait at the front until the held slot is released")
	}
	f.change(t, first, service.QueueInput{Action: "cancel", RequestID: "cancel", ID: held.ID, Version: held.Version}, 0)
	f.tick(t)
	if mine("held", 0).ID != queued.ID {
		t.Fatal("administrator lost their original queue entry")
	}
	checkDemandNotices(t, f.fileFixture, token, "queue", "已到号", 1)
}

func TestIdleDemandProtectedQueue(t *testing.T) {
	f, in := demandFixture(t)
	first, second := f.members[1], f.members[2]
	bad := in
	bad.IdleCandidate = strings.Repeat("0", 64)
	f.change(t, first, bad, 7)
	f.change(t, first, in, 0)
	f.change(t, second, in, 0)
	// Missing instance activity evidence protects the owner even with 30m of idle GPU readings.
	f.request(t, first, "queued")
	if f.request(t, second, "queued").Ahead != 1 {
		t.Fatal("new request bypassed earlier demand")
	}
	f.free(t, 2)
	f.tick(t)
	f.request(t, first, "held")
	f.request(t, second, "queued")
}

func TestIdleDemandExempt(t *testing.T) {
	f, in := demandFixture(t)
	if err := service.SetIdlePolicy(t.Context(), model.IdlePolicy{WindowMinutes: 5, IdleMinutes: 25, GraceMinutes: 30, ExemptIDs: []uint{f.members[0].id}}); err != nil {
		t.Fatal(err)
	}
	f.change(t, f.members[1], in, 7)
}

func contributeDemandCard(t *testing.T, f contentionFixture, owner uint) {
	t.Helper()
	for i, c := range f.proof.Cards {
		row := model.GPUOwnership{NodeID: f.node, UUID: c.UUID, Version: 1}
		if i == 0 {
			row.OwnerID = owner
		}
		if err := f.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func TestIdleDemandBorrowedCard(t *testing.T) {
	f, in := demandFixture(t)
	contributeDemandCard(t, f, f.members[2].owner)
	if err := service.RefreshDashboardGPUs(t.Context()); err != nil {
		t.Fatal(err)
	}
	if card := service.DashboardGPUs().Devices[f.proof.Cards[0].UUID]; !card.Requestable || !card.Contributed {
		t.Fatal("borrowed GPU missing from dashboard", card)
	}
	in.AllowBorrow = true
	m := f.members[1]
	f.change(t, m, in, 0)
	queued := f.request(t, m, "queued")
	// A host reservation arriving after admission must invalidate the review.
	if err := f.db.AutoMigrate(&model.HostGPUHold{}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDAI_HOST_GPU_SOCKET", "test.sock")
	hold := model.HostGPUHold{NodeID: f.node, UUID: f.proof.Cards[0].UUID, Account: "ddf", Phase: "pending", Reason: "等待归还"}
	if err := f.db.Create(&hold).Error; err != nil {
		t.Fatal(err)
	}
	f.tick(t)
	var decision model.GPURequest
	if err := f.db.First(&decision, queued.ID).Error; err != nil || decision.IdleDecision != "candidate_changed" || decision.IdleClaim != nil {
		t.Fatal("host hold did not protect borrowed GPU", decision.IdleDecision, err)
	}
	f.free(t, 2)
	f.tick(t)
	f.request(t, m, "held")
	checkDemandNotices(t, f.fileFixture, f.members[0].token, "idle", "归还", 0)
}

func TestIdleDemandRechecksCandidate(t *testing.T) {
	for _, scenario := range []string{"contributor-self", "no-consent", "different-group", "reallocated", "active", "booking"} {
		t.Run(scenario, func(t *testing.T) {
			f, in := demandFixture(t)
			source, m := f.members[0], f.members[1]
			switch scenario {
			case "contributor-self":
				contributeDemandCard(t, f, source.owner)
				in.AllowBorrow = true
			case "no-consent":
				contributeDemandCard(t, f, f.members[2].owner)
			case "different-group":
				contributeDemandCard(t, f, f.members[2].owner)
				in.AllowBorrow = true
				if err := f.db.Model(&model.GPUAllocation{}).Where("instance_id = ?", source.id).Update("workspace_id", "2").Error; err != nil {
					t.Fatal(err)
				}
			case "reallocated":
				var inst model.Instance
				if err := f.db.First(&inst, source.id).Error; err != nil {
					t.Fatal(err)
				}
				if err := service.SyncGPUAllocation(f.db, inst, time.Now(), "released"); err != nil {
					t.Fatal(err)
				}
				if err := service.SyncGPUAllocation(f.db, inst, time.Now(), "running"); err != nil {
					t.Fatal(err)
				}
			case "active":
				f.free(t, 0)
			case "booking":
				start := time.Now().UTC().Add(time.Hour)
				end := start.Add(time.Hour)
				in.Action, in.StartsAt, in.EndsAt = "book", &start, &end
			}
			f.change(t, m, in, 7)
			var report struct{ Requests []model.GPURequest }
			expectFileResponse(t, f.call("GET", contentionPath, m.token, "", nil, nil), 0, &report)
			if len(report.Requests) != 0 {
				t.Fatal("ineligible request entered queue")
			}
			checkDemandNotices(t, f.fileFixture, source.token, "idle", "归还", 0)
		})
	}
}

func TestIdleDemandProtectsWholeInstance(t *testing.T) {
	const second = "GPU-12345678-aaaa-aaaa-aaaa-000000000001"
	var probes atomic.Int32
	f, in := demandFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/fixture0/json"):
			fmt.Fprint(w, `{"Id":"fixture0","State":{"Status":"running","Running":true,"StartedAt":"boot"},"HostConfig":{"DeviceRequests":[{"Driver":"nvidia","DeviceIDs":["GPU-12345678-aaaa-aaaa-aaaa-000000000000","`+second+`"]}]}}`)
			return true
		case strings.HasSuffix(r.URL.Path, "/fixture0/stats"), strings.HasSuffix(r.URL.Path, "/fixture0/stop"):
			probes.Add(1)
		}
		return false
	})
	source, m := f.members[0], f.members[1]
	var inst model.Instance
	if err := f.db.First(&inst, source.id).Error; err != nil {
		t.Fatal(err)
	}
	inst.ProvisionedSpec.GpuCount = 2
	inst.GPUDeviceIDs = append(inst.GPUDeviceIDs, second)
	if err := f.db.Save(&inst).Error; err != nil {
		t.Fatal(err)
	}
	f.change(t, m, in, 0)
	f.tick(t)
	req := f.request(t, m, "queued")
	checkDemandAudit(t, f.fileFixture, f.admin, source.id, source.owner, req.ID, "denied", "capacity_or_group_protected")
	if probes.Load() != 0 {
		t.Fatal("attempted to switch a partially active GPU group")
	}
}

func TestIdleDemandPreservesReservation(t *testing.T) {
	f, in := demandFixture(t)
	m, booker := f.members[1], f.members[2]
	f.free(t, 2)
	start := time.Now().UTC().Add(time.Hour)
	end := start.Add(time.Hour)
	f.change(t, booker, service.QueueInput{Action: "book", RequestID: "book", GPUs: 1, StartsAt: &start, EndsAt: &end}, 0)
	f.free(t, 1)
	f.change(t, m, in, 0)
	f.request(t, booker, "booked")
	req := f.request(t, m, "queued")
	checkDemandAudit(t, f.fileFixture, f.admin, f.members[0].id, f.members[0].owner, req.ID, "denied", "capacity_or_group_protected")
}

func TestIdleDemandConcurrentRetries(t *testing.T) {
	f, in := demandFixture(t)
	a, b := f.members[1], f.members[2]
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 4)
	for _, m := range []contender{a, b, a, b} {
		go func() {
			input := in
			input.InstanceID = m.id
			<-start
			results <- f.json("POST", contentionPath, m.token, input)
		}()
	}
	close(start)
	for range 4 {
		expectFileResponse(t, <-results, 0, nil)
	}
	first, second := f.request(t, a, "queued"), f.request(t, b, "queued")
	if first.Ahead == 1 {
		a, b = b, a
		first, second = second, first
	}
	if first.Ahead != 0 || second.Ahead != 1 {
		t.Fatal(first, second)
	}
	f.free(t, 2)
	f.tick(t)
	f.tick(t)
	if f.request(t, a, "held").ID != first.ID || f.request(t, b, "queued").ID != second.ID {
		t.Fatal("retry changed queue identity")
	}
	checkDemandNotices(t, f.fileFixture, a.token, "queue", "已到号", 1)
	checkDemandNotices(t, f.fileFixture, b.token, "queue", "已到号", 0)
}

func checkDemandNotices(t *testing.T, f fileFixture, token, kind, fragment string, want int) {
	t.Helper()
	var inbox struct{ Rows []model.Notice }
	expectFileResponse(t, f.call("GET", "/instance/notices", token, "", nil, nil), 0, &inbox)
	count := 0
	for _, n := range inbox.Rows {
		if n.Kind == kind && strings.Contains(n.Message, fragment) {
			count++
		}
	}
	if count != want {
		t.Fatalf("wanted %d %s notices matching %q, got %+v", want, kind, fragment, inbox.Rows)
	}
}

func checkDemandAudit(t *testing.T, f fileFixture, admin string, source, owner, request uint, result, reason string) {
	t.Helper()
	var events struct{ List []system.ComputeEvent }
	expectFileResponse(t, f.call("GET", "/hostSystem/audit?action=idle.release&result="+result, admin, "", nil, nil), 0, &events)
	if len(events.List) != 1 {
		t.Fatalf("expected one %s review, got %+v", result, events.List)
	}
	e := events.List[0]
	if e.Policy != "idle.demand.v1" || e.InstanceID != source || e.OwnerID != owner || e.Reason != reason || !strings.HasPrefix(e.Target, fmt.Sprintf("queue.%d/", request)) {
		t.Fatal(e)
	}
}

// Resume from a crash after the durable stop intent but before recording its
// result. Even a later healthy inspection cannot authorize a second stop.
func TestIdleDemandInterruptedSwitch(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(fmt.Sprintf("unknown=%t", unknown), func(t *testing.T) {
			var offline atomic.Bool
			var stops, samples, removals atomic.Int32
			f, in := demandFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
				switch {
				case strings.HasSuffix(r.URL.Path, "/replacement/json"):
					fmt.Fprint(w, `{"Id":"replacement","Name":"/prepared","Config":{"Labels":{"medai.switch.previous":"fixture0"}},"HostConfig":{"RestartPolicy":{"Name":"no"}},"State":{"Status":"created"}}`)
				case r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/replacement"):
					removals.Add(1)
					w.WriteHeader(http.StatusNoContent)
				case strings.HasSuffix(r.URL.Path, "/fixture0/stop"):
					stops.Add(1)
					http.Error(w, "unexpected stop", 500)
				case strings.HasSuffix(r.URL.Path, "/fixture0/stats"):
					samples.Add(1)
					http.Error(w, "missing sample", 500)
				case offline.Load() && strings.HasSuffix(r.URL.Path, "/fixture0/json"):
					http.Error(w, "unverified release", 500)
				default:
					return false
				}
				return true
			})
			source, m := f.members[0], f.members[1]
			f.change(t, m, in, 0)
			queued := f.request(t, m, "queued")
			// Seed the persisted state a restarting worker would find.
			if err := f.db.Model(&model.GPURequest{}).Where("id = ?", queued.ID).Update("idle_claim", gorm.Expr("idle_allocation")).Error; err != nil {
				t.Fatal(err)
			}
			handoff := model.SwitchHandoff{InstanceID: source.id, NodeID: int64(f.node), UserID: int64(source.owner), WorkDirectoryID: 100, SourceID: "fixture0", CandidateID: "replacement", CandidateName: "prepared"}
			if err := f.db.Create(&handoff).Error; err != nil {
				t.Fatal(err)
			}
			offline.Store(unknown)
			samples.Store(0)
			if err := service.RecoverSwitches(t.Context()); (err != nil) != unknown {
				t.Fatalf("unexpected recovery result: %v", err)
			}
			f.tick(t)
			f.request(t, m, "queued")
			checkDemandNotices(t, f.fileFixture, m.token, "queue", "已到号", 0)
			if unknown {
				if removals.Load() != 0 {
					t.Fatal("removed candidate before verifying source")
				}
				offline.Store(false)
			}
			if err := service.RecoverSwitches(t.Context()); err != nil {
				t.Fatal(err)
			}
			if removals.Load() != 1 {
				t.Fatal("expected exactly one prepared candidate cleanup")
			}
			f.change(t, m, in, 0)
			f.tick(t)
			f.tick(t)
			if f.request(t, m, "queued").ID != queued.ID || stops.Load() != 0 || samples.Load() != 0 {
				t.Fatal("replayed interrupted handoff")
			}
			checkDemandAudit(t, f.fileFixture, f.admin, source.id, source.owner, queued.ID, "failure", "switch_unverified")
			checkDemandNotices(t, f.fileFixture, m.token, "queue", "已到号", 0)
			checkDemandNotices(t, f.fileFixture, source.token, "idle", "归还", 0)
		})
	}
}

func checkDemandUsage(t *testing.T, f fileFixture, token string, owner, instance uint, held *time.Time) {
	t.Helper()
	now := time.Now().In(time.FixedZone("CST", 8*3600))
	path := fmt.Sprintf("/instance/gpuUsage?period=custom&from=%s&to=%s&ownerId=%d", now.AddDate(0, 0, -1).Format(time.DateOnly), now.Format(time.DateOnly), owner)
	var report service.GPUReport
	expectFileResponse(t, f.call("GET", path, token, "", nil, nil), 0, &report)
	allocations := 0
	for _, row := range report.Rows {
		if row.Kind != "分配" {
			continue
		}
		allocations++
		if held == nil || row.OwnerID != owner || row.InstanceID != instance || row.Device != demandDevice || row.Status != "已释放" || row.End.After(*held) || row.CardHours <= 0 {
			t.Fatal(row)
		}
	}
	if held == nil && (allocations != 0 || report.CardHours != 0) || held != nil && allocations != 1 {
		t.Fatalf("incorrect allocation attribution: %+v", report.Rows)
	}
}

func TestIdleDemandActivityRetryAndFailedPreparation(t *testing.T) {
	var busy atomic.Bool
	var stops, checks atomic.Int32
	busy.Store(true)
	f, in := demandFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case strings.HasSuffix(r.URL.Path, "/fixture0/stats"):
			fmt.Fprint(w, `{"cpu_stats":{"cpu_usage":{"total_usage":1}},"blkio_stats":{"io_service_bytes_recursive":[]}}`)
		case strings.HasSuffix(r.URL.Path, "/fixture0/top"):
			checks.Add(1)
			if busy.Load() {
				fmt.Fprint(w, `{"Processes":[["42","1","sleep"],["43","42","python3"]]}`)
			} else {
				fmt.Fprint(w, `{"Processes":[["42","1","sleep"]]}`)
			}
		case strings.HasSuffix(r.URL.Path, "/fixture0/stop"):
			stops.Add(1)
			http.Error(w, "unexpected stop", 500)
		default:
			return false
		}
		return true
	})
	source, m := f.members[0], f.members[1]
	prev := model.ActivitySample{At: time.Now().Add(-15 * time.Second), Run: "boot", CPUTime: ptr(uint64(1)), CPU: ptr(0.0), IO: ptr(uint64(0)), Tasks: ptr(false), GPUState: "available", GPU: ptr(0.0), GPUMemory: ptr(0.0)}
	if err := f.db.Create(&model.Activity{InstanceID: source.id, OwnerID: source.owner, ContainerID: "fixture0", History: []model.ActivitySample{prev}}).Error; err != nil {
		t.Fatal(err)
	}
	f.change(t, m, in, 0)
	queued := f.request(t, m, "queued")
	f.tick(t)
	checkDemandAudit(t, f.fileFixture, f.admin, source.id, source.owner, queued.ID, "denied", "activity_changed")
	// Once the process exits, the same request reaches switch preparation.
	// The fixture deliberately has no verified work directory for activation.
	busy.Store(false)
	checks.Store(0)
	f.tick(t)
	if checks.Load() == 0 {
		t.Fatal("a transient process consumed the request")
	}
	checkDemandAudit(t, f.fileFixture, f.admin, source.id, source.owner, queued.ID, "failure", "switch_unverified")
	checks.Store(0)
	f.tick(t)
	if checks.Load() != 0 || stops.Load() != 0 || f.request(t, m, "queued").ID != queued.ID {
		t.Fatal("failed preparation was replayed or stopped the source")
	}
	checkDemandNotices(t, f.fileFixture, source.token, "idle", "归还", 0)
	checkDemandNotices(t, f.fileFixture, m.token, "queue", "已到号", 0)
}
