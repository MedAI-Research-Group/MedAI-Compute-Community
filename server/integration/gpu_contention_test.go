package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/google/uuid"
)

type contentionFixture struct {
	fileFixture
	node    uint
	proof   service.GPUProof
	members []contender
}

type contender struct {
	owner, id uint
	token     string
}

func newContentionFixture(t *testing.T, count int, overrides ...func(http.ResponseWriter, *http.Request) bool) contentionFixture {
	t.Helper()
	f := contentionFixture{fileFixture: newFileFixture(t)}
	t.Setenv("MEDAI_FEISHU_APP_ID", "")
	f.node = mockGPUNode(t, f.fileFixture, overrides...)
	if err := f.db.Model(&computenode.ComputeNode{}).Where("id = ?", f.node).Update("gpu_count", 8).Error; err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(os.Getenv("MEDAI_GPU_PROOF_FILE"))
	if err != nil || json.Unmarshal(raw, &f.proof) != nil {
		t.Fatal("fixture proof", err)
	}
	card := f.proof.Cards[0]
	f.proof.Cards = nil
	for i := range 8 {
		card.UUID = fmt.Sprintf("GPU-12345678-aaaa-aaaa-aaaa-%012d", i)
		f.proof.Cards = append(f.proof.Cards, card)
	}
	writeGPUFixture(t, "", f.proof)
	f.free(t, 0)
	login := f.memberLogin(t)
	for i := range count {
		owner, token := login(i + 1)
		quota := model.ComputeQuota{OwnerID: owner, ComputeAmounts: model.ComputeAmounts{Instances: 1, Running: 1, CPU: 12, MemoryGiB: 24, GPU: 1}}
		if err := f.db.Save(&quota).Error; err != nil {
			t.Fatal(err)
		}
		inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(f.node)), ContainerId: ptr(fmt.Sprintf("fixture%d", i)), ContainerStatus: ptr("exited"), WorkDirectoryID: ptr(uint(100 + i)), ProvisionedSpec: &model.ResourceSpec{SystemDiskGb: 20, CpuCores: 4, MemoryGb: 8}}
		if err := f.db.Create(&inst).Error; err != nil {
			t.Fatal(err)
		}
		f.members = append(f.members, contender{owner, inst.ID, token})
	}
	return f
}

func (f contentionFixture) free(t *testing.T, n int) {
	t.Helper()
	var sample strings.Builder
	for i, c := range f.proof.Cards {
		used := 4096
		if i < n {
			used = 0
		}
		fmt.Fprintf(&sample, "%d, %s, NVIDIA L20, %d, 46068, 0, 30, 0\n", i, c.UUID, used)
	}
	if err := os.WriteFile(os.Getenv("MEDAI_GPU_INVENTORY_FILE"), []byte(sample.String()), 0600); err != nil {
		t.Fatal(err)
	}
}

const contentionPath = "/instance/gpuQueue"

func (f contentionFixture) change(t *testing.T, m contender, input service.QueueInput, code int) {
	t.Helper()
	input.InstanceID = m.id
	rec := f.json("POST", contentionPath, m.token, input)
	t.Logf("%s for instance %d: %s", input.Action, m.id, rec.Body.String())
	expectFileResponse(t, rec, code, nil)
}

func (f contentionFixture) request(t *testing.T, m contender, status string) model.GPURequest {
	t.Helper()
	var report struct{ Requests []model.GPURequest }
	expectFileResponse(t, f.call("GET", contentionPath, m.token, "", nil, nil), 0, &report)
	if len(report.Requests) != 1 || report.Requests[0].InstanceID != m.id || report.Requests[0].Status != status {
		t.Fatalf("expected %s for %d, got %+v", status, m.id, report)
	}
	return report.Requests[0]
}

func (f contentionFixture) tick(t *testing.T) {
	t.Helper()
	if err := service.ProcessQueue(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestGPUFailedClaimKeepsOneArrival(t *testing.T) {
	f := newContentionFixture(t, 1)
	m := f.members[0]
	f.change(t, m, service.QueueInput{Action: "join", RequestID: "join", GPUs: 1}, 0)
	f.free(t, 1)
	f.tick(t)
	hold := f.request(t, m, "held")
	socket := os.Getenv("MEDAI_ENGINE_SOCKET")
	t.Setenv("MEDAI_ENGINE_SOCKET", filepath.Join(t.TempDir(), "offline.sock"))
	f.change(t, m, service.QueueInput{Action: "claim", RequestID: "claim", ID: hold.ID, Version: hold.Version}, 7)
	t.Setenv("MEDAI_ENGINE_SOCKET", socket)
	for range 2 {
		f.tick(t)
	}
	after := f.request(t, m, "held")
	if after.Version <= hold.Version || after.Deadline == nil || hold.Deadline == nil || !after.Deadline.Equal(*hold.Deadline) || !strings.Contains(after.Reason, "未完成开机") {
		t.Fatal(after)
	}
	var inbox struct{ Rows []model.Notice }
	expectFileResponse(t, f.call("GET", "/instance/notices", m.token, "", nil, nil), 0, &inbox)
	if len(inbox.Rows) != 1 || !strings.Contains(inbox.Rows[0].Message, "已到号") || inbox.Rows[0].Status != "local" {
		t.Fatal(inbox)
	}
}

func (f contentionFixture) at(t *testing.T, at time.Time) {
	t.Helper()
	if err := service.ProcessQueueWithClock(t.Context(), func() time.Time { return at }); err != nil {
		t.Fatal(err)
	}
}

func TestGPUEightFullQueueExpiry(t *testing.T) {
	f := newContentionFixture(t, 3)
	a, b, c := f.members[0], f.members[1], f.members[2]
	for i, m := range f.members {
		f.change(t, m, service.QueueInput{Action: "join", RequestID: "join", GPUs: 1}, 0)
		if q := f.request(t, m, "queued"); q.Position != i+1 || q.HeldAt != nil {
			t.Fatal(q)
		}
	}
	q := f.request(t, c, "queued")
	f.change(t, c, service.QueueInput{Action: "update", RequestID: "edit", GPUs: 1, ID: q.ID, Version: q.Version, AutoStart: true}, 0)
	edited := f.request(t, c, "queued")
	if !edited.AutoStart || edited.Position != 3 {
		t.Fatal(edited)
	}
	f.change(t, c, service.QueueInput{Action: "cancel", RequestID: "stale", ID: q.ID, Version: q.Version}, 7)
	f.change(t, c, service.QueueInput{Action: "cancel", RequestID: "cancel", ID: q.ID, Version: edited.Version}, 0)
	f.request(t, c, "cancelled")
	f.free(t, 1)
	expectFileResponse(t, f.json("POST", "/instance/switchSpec", c.token, service.SwitchRequest{Action: "preview", InstanceID: c.id, GPUs: ptr(int64(1))}), 7, nil)
	now := time.Now().UTC().Truncate(time.Second).Add(time.Second)
	f.at(t, now)
	first := f.request(t, a, "held")
	deadline := now.Add(10 * time.Minute)
	if first.Deadline == nil || !first.Deadline.Equal(deadline) || first.HeldAt == nil || !first.HeldAt.Equal(now) {
		t.Fatal(first)
	}
	f.at(t, deadline.Add(-time.Nanosecond))
	f.request(t, a, "held")
	f.request(t, b, "queued")
	f.at(t, deadline)
	f.at(t, deadline)
	f.request(t, a, "expired")
	next := f.request(t, b, "held")
	if next.HeldAt == nil || !next.HeldAt.Equal(deadline) {
		t.Fatal(next)
	}
	f.change(t, a, service.QueueInput{Action: "claim", RequestID: "late", ID: first.ID, Version: first.Version}, 7)
	for _, m := range []contender{a, b} {
		var inbox struct{ Rows []model.Notice }
		expectFileResponse(t, f.call("GET", "/instance/notices", m.token, "", nil, nil), 0, &inbox)
		counts := map[string]int{}
		for _, n := range inbox.Rows {
			counts[n.Kind]++
		}
		if counts["queue"] != 1 || (m == a && counts["expiry"] != 1) || (m == b && counts["expiry"] != 0) {
			t.Fatal(inbox)
		}
	}
}

func TestGPUEightDualWaitAndRevocation(t *testing.T) {
	f := newContentionFixture(t, 2)
	a, b := f.members[0], f.members[1]
	f.change(t, a, service.QueueInput{Action: "join", RequestID: "denied", GPUs: 2}, 7)
	now := time.Now().UTC()
	grant, err := service.UpdateGPUGrant(t.Context(), a.owner, false, service.GrantRequest{Action: "submit", InstanceID: a.id, GPU: 2, CPU: 24, MemoryGiB: 48, Purpose: "合成双卡实验", StartsAt: now.Add(-time.Minute), EndsAt: now.Add(13 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	review := func(action string) {
		t.Helper()
		if _, err := service.UpdateGPUGrant(t.Context(), 1, true, service.GrantRequest{Action: action, ID: grant, Reason: "合成验收"}); err != nil {
			t.Fatal(err)
		}
	}
	review("approve")
	f.change(t, a, service.QueueInput{Action: "join", RequestID: "dual", GPUs: 2}, 0)
	f.change(t, b, service.QueueInput{Action: "join", RequestID: "single", GPUs: 1}, 0)
	f.tick(t)
	wait := f.request(t, a, "queued").CreatedAt.Add(time.Hour)
	f.free(t, 1)
	f.at(t, wait)
	if q := f.request(t, a, "queued"); q.HeldAt != nil || !strings.Contains(q.Reason, "凑齐") {
		t.Fatal(q)
	}
	if q := f.request(t, b, "queued"); q.HeldAt != nil || q.Position != 2 {
		t.Fatal(q)
	}
	f.free(t, 2)
	f.at(t, wait.Add(time.Minute))
	if q := f.request(t, a, "held"); q.GPUs != 2 || q.HeldAt == nil {
		t.Fatal(q)
	}
	f.request(t, b, "queued")
	review("revoke")
	f.at(t, wait.Add(2*time.Minute))
	f.request(t, a, "cancelled")
	f.request(t, b, "held")
}

func TestGPULastCardSwitchRace(t *testing.T) {
	f := newContentionFixture(t, 2)
	f.free(t, 1)
	const path = "/instance/switchSpec"
	type outcome struct {
		member  contender
		code    int
		preview service.SwitchPreview
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	for _, m := range f.members {
		go func() {
			<-start
			rec := f.json("POST", path, m.token, service.SwitchRequest{Action: "preview", InstanceID: m.id, GPUs: ptr(int64(1))})
			var body struct {
				Code int
				Data service.SwitchPreview
			}
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
				body.Code = -1
			}
			results <- outcome{m, body.Code, body.Data}
		}()
	}
	close(start)
	winner, loser := <-results, <-results
	if loser.code == 0 {
		winner, loser = loser, winner
	}
	if winner.code != 0 || winner.preview.Token == "" || loser.code != 7 {
		t.Fatalf("preview codes %d, %d", winner.code, loser.code)
	}
	inventory := func(want int64) {
		t.Helper()
		nodes, err := service.GPUInventory(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range nodes {
			if n.ID != f.node {
				continue
			}
			if n.Reason != "" || len(n.Cards) != 8 || n.Available != want {
				t.Fatal(n)
			}
			for _, card := range n.Cards {
				if card.UUID == f.proof.Cards[0].UUID && (want == 0 && card.State == "reserved" || want == 1 && card.State == "available") {
					return
				}
			}
		}
		t.Fatal("missing last card")
	}
	inventory(0)
	// The device becomes busy after preview. Neither the original confirmation
	// nor a delayed copy may acquire it when it comes back.
	f.free(t, 0)
	confirm := service.SwitchRequest{Action: "confirm", InstanceID: winner.member.id, GPUs: ptr(int64(1)), Token: winner.preview.Token}
	expectFileResponse(t, f.json("POST", path, winner.member.token, confirm), 7, nil)
	f.free(t, 1)
	expectFileResponse(t, f.json("POST", path, winner.member.token, confirm), 7, nil)
	inventory(1)
	req := service.SwitchRequest{Action: "preview", InstanceID: loser.member.id, GPUs: ptr(int64(1))}
	var fresh service.SwitchPreview
	expectFileResponse(t, f.json("POST", path, loser.member.token, req), 0, &fresh)
	req.Action, req.Token = "cancel", fresh.Token
	expectFileResponse(t, f.json("POST", path, loser.member.token, req), 0, nil)
	inventory(1)
}

func TestGPUReplayAccountingAndFairOrder(t *testing.T) {
	f := newContentionFixture(t, 2)
	a, b := f.members[0], f.members[1]
	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(-time.Hour)
	inst := model.Instance{UserId: ptr(int64(a.owner)), NodeId: ptr(int64(f.node)), GPUDeviceIDs: []string{f.proof.Cards[0].UUID, f.proof.Cards[1].UUID}}
	inst.ID = a.id
	observe := func(minutes int, state string) {
		t.Helper()
		if err := service.SyncGPUAllocation(f.db, inst, start.Add(time.Duration(minutes)*time.Minute), state); err != nil {
			t.Fatal(err)
		}
	}
	observe(0, "running")
	observe(0, "running")
	observe(10, "pending")
	observe(20, "running")
	observe(15, "released")
	observe(30, "released")
	observe(30, "released")
	observe(25, "running")
	// Restore same-timestamp requests in the opposite order to fair dispatch.
	for _, m := range f.members {
		q := model.GPURequest{OwnerID: m.owner, NodeID: f.node, InstanceID: m.id, Status: "queued", GPUs: 1, CreatedAt: now, Version: 1}
		if err := f.db.Create(&q).Error; err != nil {
			t.Fatal(err)
		}
	}
	if q := f.request(t, b, "queued"); q.Position != 1 {
		t.Fatal(q)
	}
	f.free(t, 1)
	f.tick(t)
	f.tick(t)
	f.request(t, b, "held")
	f.request(t, a, "queued")
	for _, m := range f.members {
		want := 0.0
		if m == a {
			want = 1
		}
		if got := service.RecentCardHours(f.db, m.owner, start.Add(-time.Hour)); got != want {
			t.Fatalf("owner %d: %v card hours, want %v", m.owner, got, want)
		}
	}
}

func TestGPUStartingRestart(t *testing.T) {
	f := newContentionFixture(t, 2)
	a, b := f.members[0], f.members[1]
	// The previous process persisted the claim and died before recording
	// whether the switch completed. The engine is initially unreachable.
	q := model.GPURequest{OwnerID: a.owner, NodeID: f.node, InstanceID: a.id, Status: "starting", GPUs: 1, AutoStart: true, Version: 3, HeldAt: ptr(time.Now().Add(-time.Minute)), Deadline: ptr(time.Now().Add(9 * time.Minute)), Extra: model.ComputeAmounts{GPU: 1, CPU: 12, MemoryGiB: 24, Running: 1}}
	if err := f.db.Create(&q).Error; err != nil {
		t.Fatal(err)
	}
	socket := os.Getenv("MEDAI_ENGINE_SOCKET")
	t.Setenv("MEDAI_ENGINE_SOCKET", filepath.Join(t.TempDir(), "offline.sock"))
	f.tick(t)
	f.request(t, a, "starting")
	t.Setenv("MEDAI_ENGINE_SOCKET", socket)
	f.tick(t)
	recovered := f.request(t, a, "queued")
	if recovered.AutoStart || recovered.HeldAt != nil || recovered.Deadline != nil || !strings.Contains(recovered.Reason, "中断") {
		t.Fatal(recovered)
	}
	f.change(t, b, service.QueueInput{Action: "join", RequestID: "join", GPUs: 1}, 0)
	f.free(t, 1)
	f.tick(t)
	f.tick(t)
	if hold := f.request(t, a, "held"); hold.AutoStart || hold.ID != q.ID {
		t.Fatal(hold)
	}
	f.request(t, b, "queued")
}

func TestGPUBookingFallbackAndShortDeadline(t *testing.T) {
	f := newContentionFixture(t, 3)
	a, b, c := f.members[0], f.members[1], f.members[2]
	start := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	end := start.Add(8 * time.Minute)
	f.free(t, 1)
	book := service.QueueInput{Action: "book", RequestID: "book", StartsAt: &start, EndsAt: &end, GPUs: 1}
	f.change(t, a, book, 0)
	f.change(t, b, book, 7)
	book.RequestID, book.Waitlist = "waitlist", true
	f.change(t, b, book, 0)
	standby := f.request(t, b, "queued")
	later := end.Add(time.Hour)
	f.change(t, b, service.QueueInput{Action: "update", RequestID: "move", ID: standby.ID, Version: standby.Version, GPUs: 1, StartsAt: &end, EndsAt: &later}, 0)
	f.request(t, b, "booked")
	f.free(t, 0)
	f.change(t, c, service.QueueInput{Action: "join", RequestID: "short", GPUs: 1, ShortJob: true, EndsAt: ptr(start.Add(-time.Minute))}, 0)
	f.free(t, 1)
	cutoff := start.Add(-7 * time.Minute)
	f.at(t, cutoff.Add(-time.Second))
	short := f.request(t, c, "held")
	if short.Deadline == nil || !short.Deadline.Equal(cutoff) {
		t.Fatal(short)
	}
	f.at(t, cutoff)
	f.request(t, c, "expired")
	f.free(t, 0)
	f.at(t, start)
	if q := f.request(t, a, "queued"); !strings.Contains(q.Reason, "优先候补") {
		t.Fatal(q)
	}
	f.free(t, 1)
	f.at(t, start.Add(time.Minute))
	if q := f.request(t, a, "held"); q.Deadline == nil || !q.Deadline.Equal(end) {
		t.Fatal(q)
	}
	f.at(t, end)
	f.request(t, a, "expired")
	f.request(t, b, "held")
}

// Restore a 12-hour submission awaiting approval. The fake engine implements
// only inspection and activity sampling. No command can be started.
func TestGPUDualTrainingRestartBeforeApproval(t *testing.T) {
	f := newContentionFixture(t, 1)
	t.Setenv("MEDAI_TRAINING_KEY_FILE", "")
	m := f.members[0]
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var user system.SysUser
	must(f.db.First(&user, m.owner).Error)
	must(f.db.Model(&model.Instance{}).Where("id = ?", m.id).Updates(map[string]any{"container_id": "idle-cpu", "container_status": "running"}).Error)
	run := model.TrainingRun{OwnerID: m.owner, OwnerUUID: user.UUID.String(), SessionVersion: user.SessionVersion, InstanceID: m.id, DirectoryID: 100, NodeID: f.node, Container: "idle-cpu", Boot: "fixture-boot", Run: uuid.NewString(), Status: "queued", Submission: ptr(strings.Repeat("d", 64)), DeferredCommand: []byte("opaque"), Cards: 2, Minutes: 720, Action: "cpu", Notification: "local"}
	must(f.db.Create(&run).Error)
	q := model.GPURequest{OwnerID: m.owner, OwnerUUID: run.OwnerUUID, SessionVersion: run.SessionVersion, InstanceID: m.id, NodeID: f.node, TrainingRunID: run.ID, GPUs: 2, Status: "authorization", Version: 1, AutoStart: true, AllowSwitch: true, OriginalCID: run.Container, OriginalRun: run.Boot}
	must(f.db.Create(&q).Error)
	f.tick(t)
	f.request(t, m, "authorization")
	now := time.Now().UTC()
	grant, err := service.UpdateGPUGrant(t.Context(), m.owner, false, service.GrantRequest{Action: "submit", InstanceID: m.id, GPU: 2, CPU: 24, MemoryGiB: 48, Purpose: "合成实验", StartsAt: now.Add(-time.Minute), EndsAt: now.Add(13 * time.Hour)})
	must(err)
	_, err = service.UpdateGPUGrant(t.Context(), 1, true, service.GrantRequest{Action: "approve", ID: grant, Reason: "合成验收"})
	must(err)
	f.tick(t)
	f.tick(t)
	if row := f.request(t, m, "queued"); row.ID != q.ID || row.TrainingRunID != run.ID || row.HeldAt != nil {
		t.Fatal(row)
	}
	f.free(t, 1)
	f.tick(t)
	f.request(t, m, "queued")
	f.free(t, 2)
	for range 2 {
		f.tick(t)
		must(service.ReconcileTraining(t.Context()))
	}
	f.request(t, m, "failed")
	var rows []model.TrainingRun
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/training?ID=%d", m.id), m.token, "", nil, nil), 0, &rows)
	if len(rows) != 1 || rows[0].Run != run.Run || rows[0].Status != "interrupted" || rows[0].StartedAt != nil || !strings.Contains(rows[0].Result, "密钥") {
		t.Fatal(rows)
	}
	var inbox struct{ Rows []model.Notice }
	expectFileResponse(t, f.call("GET", "/instance/notices", m.token, "", nil, nil), 0, &inbox)
	if len(inbox.Rows) != 1 || inbox.Rows[0].Kind != "training" || !strings.Contains(inbox.Rows[0].Message, "密钥") {
		t.Fatal(inbox)
	}
	if hours := service.RecentCardHours(f.db, m.owner, now.Add(-time.Hour)); hours != 0 {
		t.Fatal(hours)
	}
}
