package integration

import (
	"encoding/json"
	"net"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

func verifyContestedCard(t *testing.T, f contentionFixture, state string, available int64) service.GPUCard {
	t.Helper()
	var nodes []service.GPUNode
	expectFileResponse(t, f.call("GET", gpuAdminPath, f.admin, "", nil, nil), 0, &nodes)
	for _, n := range nodes {
		if n.ID != f.node {
			continue
		}
		for _, c := range n.Cards {
			if c.UUID == f.proof.Cards[0].UUID && c.State == state && n.Available == available {
				return c
			}
		}
	}
	t.Fatalf("expected first GPU %s and %d available: %+v", state, available, nodes)
	return service.GPUCard{}
}

func TestGPUClaimHoldSurvivesConcurrentVerificationAndBooking(t *testing.T) {
	f := newContentionFixture(t, 2)
	a, b := f.members[0], f.members[1]
	f.change(t, a, service.QueueInput{Action: "join", RequestID: "join", GPUs: 1}, 0)
	f.free(t, 1)
	f.tick(t)
	hold := f.request(t, a, "held")
	card := verifyContestedCard(t, f, "reserved", 0)
	t.Setenv("MEDAI_GPU_VERIFIER_SOCKET", "")
	verify := service.GPUOperation{Action: "verify", NodeID: f.node, UUID: card.UUID, Reason: "contention"}
	start := time.Now().UTC().Add(time.Hour)
	end := start.Add(time.Hour)
	book := service.QueueInput{Action: "book", RequestID: "book", InstanceID: b.id, GPUs: 1, StartsAt: &start, EndsAt: &end}
	claim := service.QueueInput{Action: "claim", RequestID: "claim", ID: hold.ID, Version: hold.Version, InstanceID: a.id}

	// Only the holder may reach startup. The synthetic engine cannot start a container.
	ctx := t.Context()
	gate := make(chan struct{})
	var wg sync.WaitGroup
	var probeErr, bookErr, claimErr error
	wg.Go(func() { <-gate; probeErr = service.ChangeGPU(ctx, 1, verify) })
	wg.Go(func() { <-gate; bookErr = service.ChangeQueue(ctx, b.owner, false, book) })
	wg.Go(func() { <-gate; claimErr = service.ChangeQueue(ctx, a.owner, false, claim) })
	close(gate)
	wg.Wait()
	if probeErr == nil || !strings.Contains(probeErr.Error(), "预留") ||
		bookErr == nil || !strings.Contains(bookErr.Error(), "容量无法保证") ||
		claimErr == nil || !strings.Contains(claimErr.Error(), "未完成开机") {
		t.Fatalf("verify=%v book=%v claim=%v", probeErr, bookErr, claimErr)
	}
	report, err := service.QueueStatus(ctx, 1, true)
	if err != nil || len(report.Requests) != 1 || report.Requests[0].Status != "held" || report.Requests[0].OwnerID != a.owner {
		t.Fatalf("expected only the original holder: %+v, %v", report.Requests, err)
	}
	after := report.Requests[0]
	if after.ID != hold.ID || after.Version <= hold.Version ||
		hold.Deadline == nil || after.Deadline == nil || !after.Deadline.Equal(*hold.Deadline) ||
		after.HeldAt == nil || hold.HeldAt == nil || !after.HeldAt.Equal(*hold.HeldAt) {
		t.Fatalf("hold changed: %+v -> %+v", hold, after)
	}
	verifyContestedCard(t, f, "reserved", 0)
	// The same booking succeeds only after the holder explicitly releases the slot.
	f.change(t, a, service.QueueInput{Action: "cancel", RequestID: "release", ID: after.ID, Version: after.Version}, 0)
	f.change(t, b, book, 0)
	booked := f.request(t, b, "booked")
	if err := service.ChangeGPU(ctx, 1, verify); err == nil || !strings.Contains(err.Error(), "预留") {
		t.Fatalf("booking did not block verification: %v", err)
	}
	if got := f.request(t, b, "booked"); got.ID != booked.ID || got.Version != booked.Version {
		t.Fatal(got)
	}
	verifyContestedCard(t, f, "reserved", 0)
}

func TestGPUProbeExcludesQueueAndDoesNotBillMember(t *testing.T) {
	f := newContentionFixture(t, 2)
	a, b := f.members[0], f.members[1]
	f.free(t, 1)
	card := verifyContestedCard(t, f, "available", 1)
	// One earlier, released allocation makes an empty or incorrectly scoped report fail.
	end := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	prior := model.GPUAllocation{OwnerID: a.owner, InstanceID: a.id, NodeID: f.node, Device: card.UUID, StartedAt: end.Add(-time.Hour), ReleasedAt: &end}
	if err := f.db.Create(&prior).Error; err != nil {
		t.Fatal(err)
	}
	checkBilling := func() {
		t.Helper()
		for _, scope := range []service.UsageFilter{{Viewer: a.owner}, {Viewer: 1, Admin: true}} {
			scope.From, scope.To = prior.StartedAt.Add(-time.Minute), time.Now().UTC()
			scope.Device = card.UUID
			report, err := service.GPUUsageReport(f.db, scope)
			if err != nil || report.CardHours != 1 {
				t.Fatalf("usage %+v: %v", report, err)
			}
			allocations := 0
			for _, r := range report.Rows {
				if r.Kind == "分配" {
					allocations++
					if r.OwnerID != a.owner || r.InstanceID != a.id || r.CardHours != 1 {
						t.Fatalf("unexpected charge: %+v", r)
					}
				}
			}
			if allocations != 1 {
				t.Fatalf("expected only the prior allocation: %+v", report.Rows)
			}
		}
	}
	checkBilling()

	path := filepath.Join(t.TempDir(), "probe.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDAI_GPU_VERIFIER_SOCKET", path)
	verify := service.GPUOperation{Action: "verify", NodeID: f.node, UUID: card.UUID, Reason: "billing"}
	var wg sync.WaitGroup
	var result *httptest.ResponseRecorder
	wg.Go(func() { result = f.json("POST", gpuAdminPath, f.admin, verify) })
	defer wg.Wait()
	defer listener.Close()
	if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("ready\n")); err != nil {
		t.Fatal(err)
	}
	var req service.GPUProbeRequest
	if err := json.NewDecoder(conn).Decode(&req); err != nil || req.UUID != card.UUID || req.Attempt == "" {
		t.Fatal(req, err)
	}

	// The verifier has exclusive admission until it publishes this attempt's proof.
	verifyContestedCard(t, f, "checking", 0)
	start := time.Now().UTC().Add(time.Hour)
	until := start.Add(time.Hour)
	f.change(t, b, service.QueueInput{Action: "book", RequestID: "blocked", GPUs: 1, StartsAt: &start, EndsAt: &until}, 7)
	f.change(t, a, service.QueueInput{Action: "join", RequestID: "join", GPUs: 1}, 0)
	f.tick(t)
	waiting := f.request(t, a, "queued")
	f.change(t, a, service.QueueInput{Action: "claim", RequestID: "early", ID: waiting.ID, Version: waiting.Version}, 7)
	verifyContestedCard(t, f, "checking", 0)
	checkBilling()

	proof := &f.proof.Cards[0]
	proof.Attempt = req.Attempt
	proof.PassedAt = time.Now().UTC()
	proof.ExpiresAt = proof.PassedAt.Add(24 * time.Hour)
	writeGPUFixture(t, "", f.proof)
	if _, err := conn.Write([]byte("passed\n")); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	expectFileResponse(t, result, 0, nil)
	f.tick(t)
	if held := f.request(t, a, "held"); held.ID != waiting.ID {
		t.Fatal(held)
	}
	got := verifyContestedCard(t, f, "reserved", 0)
	if got.Verification != "passed" || got.Proof == nil || got.Proof.Attempt != req.Attempt || got.ProbeFailure != "" {
		t.Fatalf("missing admin result: %+v", got)
	}
	checkBilling()
}
