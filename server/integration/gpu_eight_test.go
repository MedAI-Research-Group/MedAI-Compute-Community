package integration

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

// This exercises the manager, database and verifier protocol on synthetic
// samples. No hardware or training is involved. See docs/gpu-eight.md.
func TestGPUEightCardRenewal(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	if err := f.db.Model(&computenode.ComputeNode{}).Where("id = ?", node).Update("gpu_count", 8).Error; err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(os.Getenv("MEDAI_GPU_PROOF_FILE"))
	var proof service.GPUProof
	if err != nil || json.Unmarshal(raw, &proof) != nil {
		t.Fatal("bad initial proof", err)
	}
	end := time.Now().UTC().Truncate(time.Second)
	start := end.Add(-25 * time.Hour)
	proof.Cards = nil
	for i := range 8 {
		proof.Cards = append(proof.Cards, service.GPUCardProof{GPUEnvironment: proof.GPUEnvironment, UUID: fmt.Sprintf("GPU-12345678-aaaa-aaaa-aaaa-%012d", i), Result: "passed", PassedAt: start, ExpiresAt: start.Add(24 * time.Hour)})
	}
	sample := func(returned int) {
		t.Helper()
		var buf strings.Builder
		for i, c := range proof.Cards {
			used := 0
			if i < 2 && i >= returned {
				used = 4096
			}
			// Reverse device indices on return. All checks must follow UUID.
			index := i
			if returned > 0 {
				index = 7 - i
			}
			fmt.Fprintf(&buf, "%d, %s, NVIDIA L20, %d, 46068, 0, 30, 0\n", index, c.UUID, used)
		}
		if err := os.WriteFile(os.Getenv("MEDAI_GPU_INVENTORY_FILE"), []byte(buf.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "v.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	t.Setenv("MEDAI_GPU_VERIFIER_SOCKET", path)
	t.Setenv("MEDAI_GPU_AUTO_VERIFY", "true")
	round := func(at time.Time, fail int, want ...int) {
		t.Helper()
		proof.CheckedAt = at.Add(-time.Minute) // separate node isolation check
		writeGPUFixture(t, "", proof)
		pending := map[string]int{}
		for _, i := range want {
			pending[proof.Cards[i].UUID] = i
		}
		done := make(chan error, 1)
		go func() { done <- service.RunGPUChecks(t.Context(), func() time.Time { return at }) }()
		for range want {
			ln.SetDeadline(time.Now().Add(6 * time.Second))
			conn, err := ln.Accept()
			if err != nil {
				t.Fatal(pending, err)
			}
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			fmt.Fprint(conn, "ready\n")
			var req service.GPUProbeRequest
			err = json.NewDecoder(conn).Decode(&req)
			i, ok := pending[req.UUID]
			if err != nil || !ok || req.Attempt == "" || req.Previous != proof.Cards[i].Attempt {
				conn.Close()
				t.Fatal("unexpected renewal", req.UUID, pending, err)
			}
			delete(pending, req.UUID)
			if i != fail {
				c := &proof.Cards[i]
				c.Attempt, c.PassedAt, c.ExpiresAt = req.Attempt, at, at.Add(24*time.Hour)
				writeGPUFixture(t, "", proof)
				refreshGPUProbeSample(t, conn)
			}
			conn.Close()
		}
		if err := <-done; (err != nil) != (fail >= 0) {
			t.Fatal("renewal outcome", at, err)
		}
	}
	check := func(want int64, states ...string) {
		t.Helper()
		nodes, err := service.GPUInventory(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range nodes {
			if n.ID != node {
				continue
			}
			if n.Reason != "" || n.Available != want || len(n.Cards) != len(states) {
				t.Fatal(n)
			}
			actual := map[string]service.GPUCard{}
			for _, c := range n.Cards {
				actual[c.UUID] = c
			}
			for i, state := range states {
				c := actual[proof.Cards[i].UUID]
				if c.State != state || state == "external" && (c.Probe != "" || c.Verification != "expired") ||
					state == "failed" && (c.Proof == nil || !c.Proof.PassedAt.Equal(start) || c.ConsecutiveFailures == 0) ||
					state == "available" && (c.Verification != "passed" || c.ConsecutiveFailures != 0) {
					t.Fatal(i, c)
				}
			}
			return
		}
		t.Fatal("missing node")
	}
	sample(0)
	round(start.Add(12*time.Hour-time.Nanosecond), -1)
	round(start.Add(12*time.Hour), 3, 2, 3, 4, 5, 6, 7)
	round(end, 3, 2, 3, 4, 5, 6, 7)
	check(5, "external", "external", "available", "failed", "available", "available", "available", "available")
	sample(1)
	check(5, "expired", "external", "available", "failed", "available", "available", "available", "available")
	round(end, 3, 0, 3)
	check(6, "available", "external", "available", "failed", "available", "available", "available", "available")
	round(end, -1, 3)
	check(7, "available", "external", "available", "available", "available", "available", "available", "available")
	sample(2)
	check(7, "available", "expired", "available", "available", "available", "available", "available", "available")
	round(end, -1, 1)
	check(8, "available", "available", "available", "available", "available", "available", "available", "available")
	proof.CPUIsolated = false
	writeGPUFixture(t, "", proof)
	nodes, err := service.GPUInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if n.ID == node && n.Available == 0 && n.Reason != "" {
			return
		}
	}
	t.Fatal("shared isolation failure must block admission", nodes)
}
