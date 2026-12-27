package integration

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
)

// Runs inside the supported Docker quota fixture with the member's existing
// two-factor credentials and pinned jumpbox host key.
func (f fileFixture) checkTransfers(t *testing.T, id uint, name, uid, dir, token string, env []string) {
	target := fmt.Sprintf("inst-%d@127.0.0.1", id)
	run := func(tool, input string, success bool, args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		options := []string{"-F", "/dev/null", "-P", "2226", "-i", filepath.Join(dir, "member"), "-oIdentitiesOnly=yes", "-oStrictHostKeyChecking=yes", "-oUserKnownHostsFile=" + filepath.Join(dir, "known_hosts"), "-oNumberOfPasswordPrompts=1"}
		cmd := exec.CommandContext(ctx, tool, append(options, args...)...)
		cmd.Env = env
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader(input)
		if err := cmd.Run(); (err == nil) != success || ctx.Err() != nil {
			t.Fatalf("%s expected success=%t, got %v", tool, success, err)
		}
	}
	payload := []byte("synthetic-private-contents")
	write := func(body []byte) {
		if err := os.WriteFile(filepath.Join(dir, "source"), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(file string, want []byte) {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil || !bytes.Equal(data, want) {
			t.Fatalf("transfer mismatch %s: %v", file, err)
		}
	}
	write(payload)
	workspace := f.assignedDirectory(t, token, id)
	// Batch mode returns a nonzero exit status on a rejected put. Keep the
	// fixture's second authentication factor enabled.
	put := func(success bool) {
		t.Helper()
		run("sftp", "put source private-code\n", success, "-oBatchMode=no", "-b", "-", target)
	}
	put(false)
	run("scp", "", false, "source", target+":artifact")
	dockerOutput(t, "exec", name, "sh", "-ec", "test ! -e /data/private-code && test ! -e /data/artifact")
	f.approveUpload(t, token, workspace, "private-code", payload)
	put(true)
	run("sftp", "get private-code result\nbye\n", true, target)
	check("result", payload)
	f.id = id
	if res := f.call("GET", f.query("raw", "private-code"), token, "", nil, nil); !bytes.Equal(res.Body.Bytes(), payload) {
		t.Fatal("web workspace cannot read SFTP upload")
	}
	f.approveUpload(t, token, workspace, "artifact", payload)
	run("scp", "", true, "source", target+":artifact")
	write([]byte("overwrite"))
	put(false)
	run("scp", "", false, "source", target+":artifact")
	for _, file := range []string{"private-code", "artifact"} {
		if strings.TrimSpace(dockerOutput(t, "exec", name, "stat", "-c", "%u:%g", "/data/"+file)) != uid+":"+uid || dockerOutput(t, "exec", name, "cat", "/data/"+file) != string(payload) {
			t.Fatal("unexpected ownership or container content")
		}
	}
	if os.Getenv("MEDAI_TEST_PROJECT_ROOT") != "" {
		large := bytes.Repeat([]byte("x"), 16<<20)
		job := f.approveUpload(t, token, workspace, "large", large)
		dockerOutput(t, "exec", name, "python3", "-c", "import os\nwith open('/data/reserved','wb') as f: os.posix_fallocate(f.fileno(),0,1016<<20)")
		write(large)
		run("scp", "", false, "source", target+":large")
		dockerOutput(t, "exec", name, "sh", "-ec", "test ! -e /data/large && rm /data/reserved")
		var failed transfer.Job
		expectFileResponse(t, f.call("GET", fmt.Sprintf("%s?id=%d", transferRoute, job), token, "", nil, nil), 0, &failed)
		if failed.State != "failed" || !strings.Contains(failed.Message, "空间不足") {
			t.Fatal("expected quota failure", failed)
		}
		f.transferAction(t, token, transfer.Request{ID: job, Action: "retry"})
		run("scp", "", true, "source", target+":large")
		run("scp", "", true, target+":large", "download")
		check("download", large)
		dockerOutput(t, "exec", name, "rm", "/data/large")
	}
	for _, action := range []string{"transfer.upload", "transfer.download"} {
		var page struct {
			List []struct {
				ActorID, OwnerID, InstanceID      uint
				Target, Result, Reason, RequestID string
			}
		}
		res := f.call("GET", fmt.Sprintf("/hostSystem/audit?instanceId=%d&action=%s", id, action), f.admin, "", nil, nil)
		expectFileResponse(t, res, 0, &page)
		success, denied := false, false
		for _, event := range page.List {
			if event.ActorID == 0 || event.OwnerID != event.ActorID || event.InstanceID != id || !strings.HasPrefix(event.Target, "workspace/") || event.RequestID == "" {
				t.Fatal("missing transfer identity or target")
			}
			success = success || event.Result == "success"
			denied = denied || event.Result == "denied" && event.Reason == "transfer_denied"
		}
		if !success || (action == "transfer.upload" && !denied) || strings.Contains(res.Body.String(), "private-code") || strings.Contains(res.Body.String(), string(payload)) {
			t.Fatal("missing or unredacted transfer audit")
		}
	}
}
