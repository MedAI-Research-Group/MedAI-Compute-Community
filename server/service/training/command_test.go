package training_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/service/training"
)

func TestSubmittedCommand(t *testing.T) {
	python := "python3"
	if runtime.GOOS == "windows" {
		python = "python"
	}
	for _, tc := range []struct{ project, command, want, output string }{
		{"my project", "echo $MEDAI_EVENT_DIR", "success", filepath.FromSlash("/data/batch.events")},
		{"my project", "cat input", "success", "synthetic"},
		{"my project", "echo diagnostic; exit 9", "failed", "[medai] exit 9"},
		{"../outside", "echo escaped", "failed", "invalid project"},
		{"link", "echo escaped", "failed", "invalid project"},
	} {
		t.Run(tc.project+tc.want, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "data")
			if err := os.MkdirAll(filepath.Join(dir, "my project"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "my project", "input"), []byte("synthetic"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, "outside"), 0700); err != nil {
				t.Fatal(err)
			}
			if tc.project == "link" {
				if err := os.Symlink("../outside", filepath.Join(dir, "link")); err != nil {
					t.Skip(err)
				}
			}
			cmd := exec.Command(python, "-I", "-S", "-c", training.Supervisor, "batch", tc.project, tc.command)
			cmd.Dir = dir
			out, _ := cmd.CombinedOutput()
			b, err := os.ReadFile(filepath.Join(dir, "batch.log"))
			if cmd.ProcessState == nil || training.Outcome(cmd.ProcessState.ExitCode(), false) != tc.want || err != nil || !strings.Contains(string(b), tc.output) || strings.Contains(string(b), "escaped") {
				t.Fatalf("out=%s log=%s err=%v", out, b, err)
			}
		})
	}
}
