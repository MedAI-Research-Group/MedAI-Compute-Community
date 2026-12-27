package training_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/service/training"
)

// A retry uses the same project and command. The supervisor supplies the
// per-run output directory even when the checkpoint basename is unchanged.
func TestRetryPreservesRunCheckpoints(t *testing.T) {
	python := "python3"
	if runtime.GOOS == "windows" {
		python = "python"
	}
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	const command = `mkdir -p "$MEDAI_EVENT_DIR" && cat input > "$MEDAI_EVENT_DIR/net-7.safetensors" && cat input`
	for _, batch := range []string{"medai-original", "medai-retry"} {
		if err := os.WriteFile(filepath.Join(project, "input"), []byte(batch), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), python, "-I", "-S", "-c", training.Supervisor, batch, "project", command)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || training.Outcome(cmd.ProcessState.ExitCode(), false) != "success" {
			log, _ := os.ReadFile(filepath.Join(root, batch+".log"))
			t.Fatalf("%s: %v output=%s log=%s", batch, err, out, log)
		}
	}
	for _, batch := range []string{"medai-original", "medai-retry"} {
		data, err := os.ReadFile(filepath.Join(root, batch+".events", "net-7.safetensors"))
		if err != nil || string(data) != batch {
			t.Fatalf("%s checkpoint=%q err=%v", batch, data, err)
		}
		log, err := os.ReadFile(filepath.Join(root, batch+".log"))
		if err != nil || string(log) != batch+"\n[medai] exit 0\n" {
			t.Fatalf("%s log=%q err=%v", batch, log, err)
		}
	}
}
