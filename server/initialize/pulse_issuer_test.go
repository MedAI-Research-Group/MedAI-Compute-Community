package initialize

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
)

// Both HTTP servers bind ephemeral loopback ports. Exchange only ports over
// the pipes at startup. After login the issuer can request synthetic history
// on the private pipe. Never expose a fixture endpoint on the router.
func checkPulseIssuer(t *testing.T, router http.Handler) {
	script := os.Getenv("MEDAI_TEST_PULSE_ISSUER")
	if script == "" {
		t.Skip("set MEDAI_TEST_PULSE_ISSUER to the absolute path of tests/compute_sso_bridge.py")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-u", script)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	scanner := bufio.NewScanner(out)
	if !scanner.Scan() {
		t.Fatal("Pulse did not start")
	}
	port, err := strconv.ParseUint(scanner.Text(), 10, 16)
	if err != nil || port == 0 {
		t.Fatal("invalid Pulse port")
	}
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", fmt.Sprintf("http://127.0.0.1:%d/api/internal/compute-sso/verify", port))
	server := httptest.NewServer(router)
	defer server.Close()
	if _, err := fmt.Fprintln(in, server.Listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	if !scanner.Scan() {
		t.Fatal("Pulse exited before verification")
	}
	if owner, seed := strings.CutPrefix(scanner.Text(), "history "); seed {
		id, err := strconv.ParseUint(owner, 10, 32)
		if err != nil || id == 0 {
			t.Fatal("invalid synthetic owner")
		}
		run := seedPulseHistory(t, uint(id))
		if _, err := fmt.Fprintln(in, run); err != nil || !scanner.Scan() {
			t.Fatal("Pulse did not verify experiment history")
		}
	}
	if scanner.Text() != "verified" {
		t.Fatal("dual-service SSO regression failed")
	}
}

// Two cards straddle Monday 2026-11-02 00:00 in Beijing. Only the last
// half hour of each belongs to the week selected in Pulse.
func seedPulseHistory(t *testing.T, owner uint) uint {
	t.Helper()
	db := global.GVA_DB
	var user system.SysUser
	if err := db.First(&user, owner).Error; err != nil || user.ExternalSub == nil {
		t.Fatal("missing linked student", err)
	}
	var binding model.ResearchBinding
	if err := db.Where("owner_uuid = ?", user.UUID.String()).Take(&binding).Error; err != nil || binding.WorkspaceID == "" {
		t.Fatal("missing student workspace", err)
	}
	end := time.Date(2026, 11, 1, 16, 30, 0, 0, time.UTC)
	start := end.Add(-time.Hour)
	for _, device := range []string{"GPU-fixture-A", "GPU-fixture-B"} {
		card := model.GPUAllocation{
			OwnerID: owner, OwnerSubject: *user.ExternalSub, WorkspaceID: binding.WorkspaceID,
			InstanceID: 8901, NodeID: 1, Device: device, StartedAt: start, ReleasedAt: &end,
		}
		if err := db.Create(&card).Error; err != nil {
			t.Fatal(err)
		}
	}
	// The numeric owner also has history predating the workspace binding,
	// in another workspace, and under a different subject. None is in scope.
	for i, identity := range []struct{ subject, workspace string }{
		{*user.ExternalSub, ""},
		{*user.ExternalSub, binding.WorkspaceID + "9"},
		{"medai-pulse:user:999999", binding.WorkspaceID},
	} {
		card := model.GPUAllocation{
			OwnerID: owner, OwnerSubject: identity.subject, WorkspaceID: identity.workspace,
			InstanceID: 8910 + uint(i), NodeID: 1, Device: fmt.Sprintf("GPU-hidden-%d", i),
			StartedAt: start, ReleasedAt: &end,
		}
		if err := db.Create(&card).Error; err != nil {
			t.Fatal(err)
		}
	}
	var visible uint
	for i, workspace := range []string{binding.WorkspaceID, binding.WorkspaceID + "9", ""} {
		run := model.TrainingRun{
			Run:     fmt.Sprintf("ddaaa5cf-536f-40c0-ad11-60cdb8992eb%d", i),
			OwnerID: owner, OwnerUUID: user.UUID.String(), OwnerSubject: *user.ExternalSub,
			InstanceID: 8901, NodeID: 1, CreatedAt: start, StartedAt: &start, FinishedAt: &end,
			Metadata: model.RunMetadata{WorkspaceID: workspace, Direction: "影像"},
			Status:   "success", Project: "/data/private-fixture", Result: "private-fixture",
		}
		if err := db.Create(&run).Error; err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			visible = run.ID
		}
	}
	return visible
}
