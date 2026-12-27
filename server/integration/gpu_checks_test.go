package integration

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

func TestGPUChecksAcrossMidnight(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	t.Setenv("MEDAI_GPU_VERIFIER_SOCKET", filepath.Join(t.TempDir(), "offline.sock"))
	t.Setenv("MEDAI_GPU_AUTO_VERIFY", "true")
	data, err := os.ReadFile(os.Getenv("MEDAI_GPU_PROOF_FILE"))
	var p service.GPUProof
	if err != nil || json.Unmarshal(data, &p) != nil {
		t.Fatal(err)
	}
	p.CheckedAt = time.Now().UTC().Truncate(24 * time.Hour)
	start := p.CheckedAt.Add(-time.Hour)
	for i := range p.Cards {
		p.Cards[i].PassedAt = start
		p.Cards[i].ExpiresAt = start.Add(24 * time.Hour)
	}
	writeGPUFixture(t, "", p)
	sample := os.Getenv("MEDAI_GPU_INVENTORY_FILE")
	busy := "0, " + p.Cards[1].UUID + ", NVIDIA L20, 1, 46068, 0, 30, 0\n"
	if err := os.WriteFile(sample, []byte("1, "+verifyUUID+", NVIDIA L20, 0, 46068, 0, 30, 0\n"+busy), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		age      time.Duration
		failures int
	}{
		{12*time.Hour - time.Nanosecond, 0}, {12 * time.Hour, 1}, {12*time.Hour + 30*time.Minute, 2},
	} {
		now := start.Add(tc.age)
		err := service.RunGPUChecks(t.Context(), func() time.Time { return now })
		if (err != nil) != (tc.failures > 0) {
			t.Fatal(tc, err)
		}
		cards := inventoryCards(t, node)
		if cards[0].ConsecutiveFailures != tc.failures || cards[1].ConsecutiveFailures != 0 || cards[0].NextCheckAt.IsZero() ||
			tc.failures > 0 && (cards[0].ProbeFailure == "" || !cards[0].Proof.PassedAt.Equal(start)) {
			t.Fatal(tc, cards)
		}
	}
}

func TestGPUChecksYieldToBookingDuringEarlierProbe(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	data, err := os.ReadFile(os.Getenv("MEDAI_GPU_PROOF_FILE"))
	var p service.GPUProof
	if err != nil || json.Unmarshal(data, &p) != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	p.Cards[0].PassedAt = now.Add(-12 * time.Hour)
	p.Cards[0].ExpiresAt = now.Add(12 * time.Hour)
	clock := func() time.Time { return now }
	t.Setenv("MEDAI_GPU_AUTO_VERIFY", "")
	t.Setenv("MEDAI_GPU_VERIFIER_SOCKET", filepath.Join(t.TempDir(), "offline.sock"))
	// Seed a single failed attempt on the expired card before routine renewal is due.
	p.CheckedAt = now.Add(-time.Minute)
	p.Cards[1].PassedAt = now.Add(-25 * time.Hour)
	p.Cards[1].ExpiresAt = now.Add(-time.Hour)
	writeGPUFixture(t, "", p)
	if err := service.RunGPUChecks(t.Context(), func() time.Time { return now.Add(-time.Second) }); err == nil {
		t.Fatal("expected failed probe")
	}
	path := filepath.Join(t.TempDir(), "check.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	t.Setenv("MEDAI_GPU_VERIFIER_SOCKET", path)
	done := make(chan error, 1)
	go func() { done <- service.RunGPUChecks(t.Context(), clock) }()
	l.SetDeadline(time.Now().Add(5 * time.Second))
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(8 * time.Second))
	conn.Write([]byte("ready\n"))
	var req service.GPUProbeRequest
	if err := json.NewDecoder(conn).Decode(&req); err != nil || req.UUID != p.Cards[1].UUID {
		t.Fatal(req, err)
	}
	l.Close()
	inst := model.Instance{UserId: ptr(int64(1)), NodeId: ptr(int64(node)), ContainerId: ptr("stopped"), ContainerStatus: ptr("exited"), WorkDirectoryID: ptr(uint(21)), ProvisionedSpec: &model.ResourceSpec{CpuCores: 4, MemoryGb: 8, SystemDiskGb: 20}}
	if err := f.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	start := now.Add(5 * time.Minute)
	expectFileResponse(t, f.json("POST", "/instance/gpuQueue", f.admin, map[string]any{"action": "book", "requestId": "near", "instanceId": inst.ID, "gpus": 1, "startsAt": start, "endsAt": start.Add(time.Hour)}), 0, nil)
	p.Cards[1].Attempt = req.Attempt
	p.Cards[1].PassedAt = now
	p.Cards[1].ExpiresAt = now.Add(24 * time.Hour)
	writeGPUFixture(t, "", p)
	conn.Write([]byte("passed\n"))
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	cards := inventoryCards(t, node)
	if cards[0].State != "reserved" || cards[0].Probe != "" || cards[1].State != "available" || cards[1].ConsecutiveFailures != 0 || cards[1].ProbeFailure != "" {
		t.Fatal(cards)
	}
}

func inventoryCards(t *testing.T, node uint) []service.GPUCard {
	t.Helper()
	nodes, err := service.GPUInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if n.ID == node && len(n.Cards) == 2 {
			return n.Cards
		}
	}
	t.Fatal(nodes)
	return nil
}

func TestGPUChecksWaitForExpiredCardReturn(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	t.Setenv("MEDAI_GPU_VERIFIER_SOCKET", filepath.Join(t.TempDir(), "offline.sock"))
	t.Setenv("MEDAI_GPU_AUTO_VERIFY", "true")
	path := os.Getenv("MEDAI_GPU_INVENTORY_FILE")
	data, err := os.ReadFile(os.Getenv("MEDAI_GPU_PROOF_FILE"))
	var p service.GPUProof
	if err != nil || json.Unmarshal(data, &p) != nil {
		t.Fatal(err)
	}
	now := p.CheckedAt
	p.CheckedAt = now.Add(-time.Hour)
	writeGPUFixture(t, "", p)
	data, err = os.ReadFile(os.Getenv("MEDAI_GPU_PROOF_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		offset time.Duration
		state  string
	}{
		{-time.Nanosecond, "available"}, {0, "expired"}, {time.Nanosecond, "expired"},
	} {
		cards := []service.GPUCard{{UUID: p.Cards[1].UUID, State: "available"}}
		if err := service.QualifyGPUCards(cards, string(data), p.GPUEnvironment, now.Add(tc.offset)); err != nil || cards[0].State != tc.state {
			t.Fatal(tc, cards, err)
		}
	}
	busy := "1, " + verifyUUID + ", NVIDIA L20, 120, 46068, 10, 30, 0\n"
	second := "0, " + p.Cards[1].UUID + ", NVIDIA L20, "
	write := func(used string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(busy+second+used+", 46068, 0, 30, 0\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	clock := func() time.Time { return now }
	write("500")
	if err := service.RunGPUChecks(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	if cards := inventoryCards(t, node); cards[1].State != "external" || cards[1].Verification != "expired" || cards[1].Probe != "" {
		t.Fatal(cards)
	}
	write("0")
	t.Setenv("MEDAI_GPU_AUTO_VERIFY", "false")
	if err := service.RunGPUChecks(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	if cards := inventoryCards(t, node); cards[1].State != "expired" || !cards[1].NextCheckAt.IsZero() {
		t.Fatal(cards)
	}
	t.Setenv("MEDAI_GPU_AUTO_VERIFY", "true")
	if err := service.RunGPUChecks(t.Context(), clock); err == nil {
		t.Fatal("returned card must be probed")
	}
	if cards := inventoryCards(t, node); cards[0].State != "external" || cards[1].State != "failed" || cards[1].ConsecutiveFailures != 1 {
		t.Fatal(cards)
	}
}
