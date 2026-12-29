package instance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGPUProbeFailureReason(t *testing.T) {
	const fallback = "探针超时、未通过或未返回有效结果"
	card := &GPUCard{UUID: "gpu-a", Proof: &GPUCardProof{
		UUID: "GPU-A", Attempt: "current", Result: "failed", Reason: "探针退出后检查失败：仍有计算进程",
	}}
	if got := card.probeFailureReason("current"); got != card.Proof.Reason {
		t.Fatal(got)
	}
	for _, stale := range []*GPUCard{nil, {}, {UUID: "gpu-b", Proof: card.Proof},
		{UUID: "gpu-a", Proof: &GPUCardProof{UUID: "gpu-a", Attempt: "current", Result: "checking", Reason: "复验中"}}} {
		if got := stale.probeFailureReason("current"); got != fallback {
			t.Fatal(got)
		}
	}
	if got := card.probeFailureReason("new-attempt"); got != fallback {
		t.Fatal(got)
	}
}

func TestGPUProbeSampleOverlap(t *testing.T) {
	const id = "GPU-12345678-1234-1234-1234-123456789abc"
	const row = "0, " + id + ", NVIDIA L20, 512, 46068, 0, 31, 0"
	path := filepath.Join(t.TempDir(), "inventory.csv")
	if err := os.WriteFile(path, []byte(row), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	sampled := now.Add(-time.Second)
	if err := os.Chtimes(path, sampled, sampled); err != nil {
		t.Fatal(err)
	}
	env := GPUEnvironment{NodeID: 1, EngineID: "engine", Generation: "boot", Driver: "580", Runtime: "runtime", Image: "sha256:" + strings.Repeat("a", 64), Policy: "single-v2"}
	proof, err := json.Marshal(GPUProof{GPUEnvironment: env, CPUIsolated: true, CheckedAt: now, Cards: []GPUCardProof{
		{GPUEnvironment: env, UUID: id, Result: "passed", Attempt: "current", PassedAt: now, ExpiresAt: now.Add(time.Hour)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	// A valid host proof and an in-range inventory can describe different
	// instants. The probe's own CUDA allocation is still in this sample.
	data, at, err := gpuFileSnapshot(path, 20*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	cards, err := parseGPUCards(data)
	if err != nil || QualifyGPUCards(cards, string(proof), env, now) != nil {
		t.Fatal("invalid probe fixture", err)
	}
	c := &cards[0]
	ApplyGPUControl(c, false, "checking", "")
	t.Logf("proof=%s state=%s used=%d MiB", c.Verification, c.State, c.UsedMiB)
	if c.Verification != "passed" || c.State != "external" || c.UsedMiB != 512 || !at.Before(c.Proof.PassedAt) {
		t.Fatal(c)
	}
	// The collector publishes a new file after the success reply.
	next := path + ".next"
	if err := os.WriteFile(next, []byte(strings.Replace(row, "512", "0", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	fresh := time.Now()
	if err := os.Chtimes(next, fresh, fresh); err != nil {
		t.Fatal(err)
	}
	published := make(chan error, 1)
	go func() { published <- os.Rename(next, path) }()
	waitForGPUInventory(path, now, 2*time.Second)
	if err := <-published; err != nil {
		t.Fatal(err)
	}
	data, at, err = gpuFileSnapshot(path, 20*time.Second)
	if err != nil || !at.After(now) {
		t.Fatal("missing fresh inventory", at, err)
	}
	cards, err = parseGPUCards(data)
	if err != nil || cards[0].State != "available" {
		t.Fatal(cards, err)
	}
}

func TestGPUProof(t *testing.T) {
	const id = "GPU-12345678-1234-1234-1234-123456789abc"
	const row = "0, " + id + ", NVIDIA L20, 0, 46068, 0, 30, 0"
	for _, tc := range []struct{ sample, state string }{
		{row, "available"},
		{strings.Replace(row, "30, 0", "30.58, 0", 1), "available"},
		{strings.Replace(row, "30, 0", "84.99, 0", 1), "available"},
		{strings.Replace(row, "30, 0", "85.00, 0", 1), "unhealthy"},
		{strings.Replace(row, "30, 0", "NaN, 0", 1), "unknown"},
		{strings.Replace(row, "30, 0", "+Inf, 0", 1), "unknown"},
		{strings.Replace(row, "30, 0", "85, 0", 1), "unhealthy"}, {row[:len(row)-1] + "1", "unhealthy"}, {row[:len(row)-1] + "N/A", "unknown"}, {strings.Replace(row, "0, 46068", "1, 46068", 1), "external"},
	} {
		cards, err := parseGPUCards(tc.sample)
		if err != nil || cards[0].State != tc.state {
			t.Fatal(cards, err)
		}
	}
	for _, bad := range []string{"", row + "\n" + row, strings.Replace(row, id, "0", 1)} {
		if _, err := parseGPUCards(bad); err == nil {
			t.Fatal(bad)
		}
	}
	path := filepath.Join(t.TempDir(), "gpu.csv")
	if err := os.WriteFile(path, []byte(row), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := gpuFile(path, time.Minute); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := gpuFile(path, time.Second); err == nil {
		t.Fatal("stale sample")
	}
}

func TestGPUQualification(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	env := GPUEnvironment{NodeID: 2, EngineID: "engine", Generation: "boot-b", Driver: "580", Runtime: "1.1", Image: "sha256:" + strings.Repeat("a", 64), Policy: "v1"}
	a, b := "GPU-12345678-1234-1234-1234-123456789abc", "GPU-12345678-1234-1234-1234-123456789abd"
	valid := GPUCardProof{GPUEnvironment: env, UUID: b, Result: "passed", PassedAt: now.Add(-time.Hour), ExpiresAt: now.Add(23 * time.Hour)}
	proof := GPUProof{GPUEnvironment: env, CPUIsolated: true, CheckedAt: now, Cards: []GPUCardProof{valid}}
	for _, tc := range []struct {
		state  string
		change func(*GPUCardProof)
	}{
		{"expired", func(c *GPUCardProof) { c.PassedAt = now.Add(-24 * time.Hour); c.ExpiresAt = now }},
		{"failed", func(c *GPUCardProof) { c.Result = "failed" }},
		{"checking", func(c *GPUCardProof) { c.Result = "checking" }},
		{"unverified", func(c *GPUCardProof) { c.Generation = "boot-a" }},
		{"unverified", func(c *GPUCardProof) { c.NodeID++ }},
		{"unverified", func(c *GPUCardProof) { c.Driver = "570" }},
		{"unverified", func(c *GPUCardProof) { c.UUID = "GPU-12345678-1234-1234-1234-123456789abe" }},
		{"unverified", func(c *GPUCardProof) { c.ExpiresAt = now.Add(24 * time.Hour) }},
	} {
		bad := valid
		bad.UUID = a
		tc.change(&bad)
		proof.Cards = []GPUCardProof{bad, valid}
		data, _ := json.Marshal(proof)
		cards := []GPUCard{{Index: 1, UUID: b, State: "available"}, {Index: 0, UUID: a, State: "available"}}
		if err := QualifyGPUCards(cards, string(data), env, now); err != nil || cards[0].State != "available" || cards[0].Verification != "passed" || cards[1].State == "available" || cards[1].Verification != tc.state {
			t.Fatalf("%s: %+v %v", tc.state, cards, err)
		}
	}
}

func TestGPUSharedIsolation(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	env := GPUEnvironment{NodeID: 2, EngineID: "engine", Generation: "boot-b", Driver: "580", Runtime: "1.1", Image: "sha256:" + strings.Repeat("a", 64), Policy: "v1"}
	if _, err := ReadGPUProof("engine cpu-isolated GPU-12345678-1234-1234-1234-123456789abc", env, now); err == nil {
		t.Fatal("legacy proof accepted")
	}
	for _, change := range []func(*GPUProof){
		func(p *GPUProof) { p.CPUIsolated = false },
		func(p *GPUProof) { p.CheckedAt = now.Add(-24 * time.Hour) },
		func(p *GPUProof) { p.EngineID = "other" },
		func(p *GPUProof) { p.Generation = "boot-a" },
		func(p *GPUProof) { p.Runtime = "old" },
		func(p *GPUProof) { p.Policy = "old" },
		func(p *GPUProof) { p.Image = "sha256:" + strings.Repeat("b", 64) },
	} {
		p := GPUProof{GPUEnvironment: env, CPUIsolated: true, CheckedAt: now}
		change(&p)
		data, _ := json.Marshal(p)
		if _, err := ReadGPUProof(string(data), env, now); err == nil {
			t.Fatalf("accepted stale node proof: %s", data)
		}
	}
}
