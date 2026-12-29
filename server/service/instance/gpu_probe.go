package instance

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Longer than the complete socket exchange. An interrupted attempt never
// graduates to success, even if the host published a result before the crash.
const probeLease = 3 * time.Minute

func reconcileInterruptedProbes(db *gorm.DB, r *nodeResources, now time.Time) {
	for i := range r.cards {
		c := &r.cards[i]
		if c.Probe != "checking" || now.Sub(c.probeStarted) < probeLease ||
			c.Verification == "checking" || !probeIdle(r, c) {
			continue
		}
		const reason = "复验中断或超时，已核对空闲状态，需重新验证"
		event := model.GPUControlEvent{NodeID: r.node.ID, UUID: c.UUID, Attempt: c.probeAttempt,
			Action: "recover", Result: "failed", Reason: reason}
		err := db.Transaction(func(tx *gorm.DB) error {
			result := tx.Model(&model.GPUControl{}).
				Where("node_id = ? AND uuid = ? AND attempt = ? AND probe = ?", r.node.ID, strings.ToLower(c.UUID), c.probeAttempt, "checking").
				Updates(map[string]any{"probe": "failed", "failure": reason, "verified_attempt": "",
					"consecutive_failures": c.ConsecutiveFailures + 1})
			if result.Error != nil || result.RowsAffected != 1 {
				return errGPUControl
			}
			return tx.Create(&event).Error
		})
		if err == nil {
			ApplyGPUControl(c, c.Isolated, "failed", c.IsolationReason)
			c.ProbeFailure = reason
			c.ConsecutiveFailures++
		}
	}
}

type GPUProbeRequest struct {
	Environment GPUEnvironment `json:"environment"`
	UUID        string         `json:"uuid"`
	Attempt     string         `json:"attempt"`
	Previous    string         `json:"previous"`
}

var errProbeDeferred = errors.New("设备已占用、已预留、复验中或环境不可用")

func probeCardIdle(c *GPUCard) bool {
	return c.container == "" && c.Health == "正常" && c.Utilization == 0 && c.UsedMiB == 0
}

func probeIdle(r *nodeResources, c *GPUCard) bool {
	if r.gpuUnavailable || !value(r.node.IsOnShelf) || !probeCardIdle(c) {
		return false
	}
	switch c.State {
	case "available", "paused", "isolated", "expired", "unverified", "failed", "checking":
		return true
	}
	return false
}

// A stale dashboard action must not take a newly available GPU out of service.
func canVerifyFromDashboard(c *GPUCard) bool {
	return (c.State == "unverified" || c.State == "expired" || c.State == "failed") &&
		c.HostReason == "" && !c.Isolated && c.Probe != "checking" && c.Verification != "checking" && probeCardIdle(c)
}

func beginProbe(ctx context.Context, actor uint, in GPUOperation) (GPUProbeRequest, error) {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	var req GPUProbeRequest
	r, c, err := gpuTarget(ctx, in)
	if err != nil {
		return req, err
	}
	if !probeIdle(r, c) || c.Probe == "checking" || c.Verification == "checking" {
		return req, errProbeDeferred
	}
	if in.ControlKey != "" && !canVerifyFromDashboard(c) {
		return req, errors.New("设备状态已变化，请刷新后核对是否仍需复验")
	}
	if actor == 0 && !automaticProbeDue(c, gpuNow(ctx)) {
		return req, errProbeDeferred
	}
	if in.returned && (c.State != "expired" || c.Probe != "" || !c.matchesVerifiedAttempt() || !r.eligible(c.UUID, 0, false)) {
		return req, errProbeDeferred
	}
	req = GPUProbeRequest{Environment: r.environment, UUID: c.UUID, Attempt: uuid.NewString()}
	if c.Proof != nil {
		req.Previous = c.Proof.Attempt
	}
	control := model.GPUControl{NodeID: in.NodeID, UUID: strings.ToLower(c.UUID), Isolated: c.Isolated, Reason: c.IsolationReason, Probe: "checking", StartedAt: gpuNow(ctx), Attempt: req.Attempt,
		RequestsPaused: c.RequestsPaused, ConsecutiveFailures: c.ConsecutiveFailures, Failure: c.ProbeFailure}
	event := model.GPUControlEvent{Actor: actor, NodeID: in.NodeID, UUID: c.UUID, Reason: in.Reason, Action: "verify", Result: "checking", Attempt: req.Attempt}
	return req, saveControl(global.GVA_DB.WithContext(ctx), &control, event)
}

// Return the wall-clock time of the verifier's success reply, or zero on failure.
// Inventory timestamps use the host clock, independently of the scheduling clock.
func requestProbe(ctx context.Context, in GPUOperation, req GPUProbeRequest) time.Time {
	path := os.Getenv("MEDAI_GPU_VERIFIER_SOCKET")
	if path == "" {
		return time.Time{}
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return time.Time{}
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	reader := bufio.NewReaderSize(conn, 128)
	if line, err := reader.ReadSlice('\n'); err != nil || string(line) != "ready\n" {
		return time.Time{}
	}
	conn.SetDeadline(time.Now().Add(110 * time.Second))
	// Re-read actual grants and reservations after connecting. The socket never
	// gets credentials, caller-supplied code or mount paths.
	provisionMu.Lock()
	r, c, err := gpuTarget(ctx, in)
	ready := err == nil && r.environment == req.Environment && probeIdle(r, c) &&
		c.Probe == "checking" && c.probeAttempt == req.Attempt && gpuNow(ctx).Sub(c.probeStarted) < probeLease
	if ready {
		ready = json.NewEncoder(conn).Encode(req) == nil
	}
	provisionMu.Unlock()
	if !ready {
		return time.Time{}
	}
	line, err := reader.ReadSlice('\n')
	if err != nil || string(line) != "passed\n" {
		return time.Time{}
	}
	return time.Now()
}

// ReverifyGPU is shared by administrators and the timer (actor zero). A
// disconnected browser cannot cancel the final reconciliation or release a hold.
func ReverifyGPU(ctx context.Context, actor uint, in GPUOperation) error {
	if in.NodeID == 0 || in.Action != "verify" || !in.validTarget() || strings.TrimSpace(in.Reason) == "" || len(in.Reason) > 600 {
		return errGPUControl
	}
	req, err := beginProbe(ctx, actor, in)
	if err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	repliedAt := requestProbe(ctx, in, req)
	if !repliedAt.IsZero() {
		// The last five-second sample can still include the probe's own CUDA
		// process. Keep the checking hold, but let other admissions proceed.
		waitForGPUInventory(os.Getenv("MEDAI_GPU_INVENTORY_FILE"), repliedAt, 12*time.Second)
	}
	provisionMu.Lock()
	defer provisionMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	var control model.GPUControl
	if db.Where("node_id = ? AND uuid = ? AND attempt = ? AND probe = ?", in.NodeID, strings.ToLower(req.UUID), req.Attempt, "checking").First(&control).Error != nil {
		return errGPUControl
	}
	r, c, err := gpuTarget(ctx, in)
	if gpuNow(ctx).Sub(control.StartedAt) >= probeLease {
		return errGPUControl
	}
	event := model.GPUControlEvent{Actor: actor, NodeID: in.NodeID, UUID: req.UUID, Action: "verify", Reason: in.Reason, Attempt: req.Attempt, Result: "failed"}
	control.Probe = "failed"
	switch {
	case repliedAt.IsZero():
		control.Failure = c.probeFailureReason(req.Attempt)
	case err != nil:
		control.Failure = "复验结束时无法读取设备状态"
	case !r.inventoryAt.After(repliedAt):
		control.Failure = "复验结束后未收到新的 GPU 采样"
	case r.gpuUnavailable || r.environment != req.Environment:
		control.Failure = "复验结束时无法确认节点或验证环境一致"
	case c.Verification != "passed" || c.Proof == nil || c.Proof.Attempt != req.Attempt || c.Proof.PassedAt.Before(control.StartedAt):
		control.Failure = "未收到本轮有效的逐卡证明"
	case !probeIdle(r, c):
		control.Failure = "复验结束后设备未确认空闲：" + c.Reason
	default:
		control.Probe, control.Failure, control.VerifiedAttempt = "", "", req.Attempt
		event.Result = "passed"
	}
	if control.Failure == "" {
		control.ConsecutiveFailures = 0
	} else {
		control.ConsecutiveFailures++
	}
	if err := saveControl(db, &control, event); err != nil {
		return err
	}
	if control.Failure != "" {
		return errors.New(control.Failure)
	}
	return nil
}
