package instance

import (
	"context"
	"errors"
	"os"
	"strconv"
	"time"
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
	case "available":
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

// RunGPUChecks serializes probes without holding the admission lock during
// socket I/O. A failed device must not prevent checks on its neighbours.
func RunGPUChecks(ctx context.Context, clock func() time.Time) error {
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
			if !automaticProbeDue(&c, gpuNow(ctx)) {
				continue
			}
			op := GPUOperation{NodeID: node.ID, UUID: c.UUID, Action: "verify", Reason: "自动复验 · " + c.Reason}
			if c.State == "available" {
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
		if err := ReverifyGPU(ctx, 0, op); err != nil && !errors.Is(err, errProbeDeferred) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
