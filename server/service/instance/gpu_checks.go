package instance

import (
	"context"
	"errors"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpuguard"
	"go.uber.org/zap"
)

type gpuClockKey struct{}

// Keep the scan and each admission on the same clock. Socket deadlines and
// freshness of host files still use elapsed wall time.
func gpuNow(ctx context.Context) time.Time {
	if clock, ok := ctx.Value(gpuClockKey{}).(func() time.Time); ok {
		return clock().UTC()
	}
	return time.Now().UTC()
}

func GPUChecksEnabled() bool {
	setting := os.Getenv("MEDAI_GPU_AUTO_VERIFY")
	enabled, _ := strconv.ParseBool(setting)
	return os.Getenv("MEDAI_GPU_VERIFIER_SOCKET") != "" && (setting == "" || enabled)
}

func automaticProbeDue(c *GPUCard, now time.Time) bool {
	if c.Isolated || c.Probe == "checking" || c.Verification == "checking" {
		return false
	}
	switch c.State {
	case "expired", "unverified", "failed":
		return true
	case "available", "paused":
		return c.Proof != nil && !now.Before(c.Proof.PassedAt.Add(12*time.Hour))
	}
	return false
}

func nextGPUCheck(c *GPUCard, now time.Time) time.Time {
	if c.Isolated {
		return time.Time{}
	}
	const tick = 30 * time.Minute
	next := now.Truncate(tick).Add(tick)
	if c.Probe == "" && c.Verification == "passed" {
		due := c.Proof.PassedAt.Add(12 * time.Hour)
		if c.Proof.ExpiresAt.Before(due) {
			due = c.Proof.ExpiresAt
		}
		if due.After(next) {
			next = due.Add(tick - time.Nanosecond).Truncate(tick)
		}
	}
	return next
}

// The host verifier handles a single handshake at a time. Never wait for it
// under provisionMu. Both the periodic and return paths recheck eligibility
// after acquiring this lock.
var automaticProbeMu sync.Mutex

func automaticProbe(ctx context.Context, op GPUOperation) error {
	automaticProbeMu.Lock()
	defer automaticProbeMu.Unlock()
	return ReverifyGPU(ctx, 0, op)
}

// A return outlives the HTTP request. A failed or interrupted verification
// stays unavailable and the regular GPU check timer handles later retries.
func verifyReturnedGPUs(node uint, devices []string) {
	ctx := context.Background()
	for _, id := range devices {
		if !GPUChecksEnabled() {
			return
		}
		op := GPUOperation{NodeID: node, UUID: id, Action: "verify", Reason: "闲置显卡归还后自动复验", returned: true}
		if err := automaticProbe(ctx, op); err != nil {
			if !errors.Is(err, errProbeDeferred) {
				global.GVA_LOG.Warn("闲置显卡归还后复验未通过", zap.Error(err))
			}
			continue
		}
		if err := ProcessQueue(ctx); err != nil {
			global.GVA_LOG.Warn("复验后等待下轮队列调度", zap.Error(err))
		}
	}
}

// RunGPUChecks serializes probes without holding the admission lock during
// socket I/O. A failed device must not prevent checks on its neighbours.
func RunGPUChecks(ctx context.Context, clock func() time.Time) error {
	return runGPUChecks(ctx, clock, false)
}

// Only fill missing proofs on guarded hosts. Never retry failed probes on
// service restarts or bring forward routine renewals.
func CheckUnverifiedGPUs(ctx context.Context) error {
	if guard := gpuguard.Read(false); guard == nil || guard.State != "healthy" {
		return nil
	}
	return runGPUChecks(ctx, time.Now, true)
}

func runGPUChecks(ctx context.Context, clock func() time.Time, startup bool) error {
	if !GPUChecksEnabled() {
		return nil
	}
	ctx = context.WithValue(ctx, gpuClockKey{}, clock)
	nodes, err := GPUInventory(ctx)
	if err != nil {
		return err
	}
	var urgent, routine []GPUOperation
	for _, node := range nodes {
		if node.Reason != "" {
			continue
		}
		for _, c := range node.Cards {
			if (startup && c.State != "unverified") || !automaticProbeDue(&c, gpuNow(ctx)) {
				continue
			}
			op := GPUOperation{NodeID: node.ID, UUID: c.UUID, Action: "verify", Reason: "自动复验 · " + c.Reason}
			if c.State == "available" || c.State == "paused" {
				routine = append(routine, op)
			} else {
				urgent = append(urgent, op)
			}
		}
	}
	var failures []error
	for _, op := range append(urgent, routine...) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := automaticProbe(ctx, op); err != nil && !errors.Is(err, errProbeDeferred) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
