package training_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/service/training"
)

func TestDetachedTraining(t *testing.T) {
	python, err := exec.LookPath("python3")
	if runtime.GOOS == "windows" {
		python, err = exec.LookPath("python")
	}
	if err != nil {
		t.Skip("requires Python 3")
	}
	for _, tc := range []struct {
		script, want string
		cancel       bool
	}{
		{"echo diagnostic; exit 0", "success", false},
		{"echo diagnostic; exit 42", "failed", false},
		{"echo diagnostic; sleep 30", "cancelled", true},
	} {
		t.Run(tc.want, func(t *testing.T) {
			if tc.cancel && runtime.GOOS == "windows" {
				t.Skip("POSIX process groups")
			}
			dir := t.TempDir()
			cmd := exec.Command(python, "-I", "-S", "-c", training.Supervisor, "batch", "", tc.script)
			cmd.Dir = dir
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			if tc.cancel {
				deadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(deadline) {
					if b, _ := os.ReadFile(filepath.Join(dir, "batch.log")); len(b) > 0 {
						break
					}
					time.Sleep(50 * time.Millisecond)
				}
				if err := os.WriteFile(filepath.Join(dir, "batch.cancel"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			_ = cmd.Wait()
			if got := training.Outcome(cmd.ProcessState.ExitCode(), tc.cancel); got != tc.want {
				t.Fatalf("exit %d => %s", cmd.ProcessState.ExitCode(), got)
			}
			if b, _ := os.ReadFile(filepath.Join(dir, "batch.log")); len(b) == 0 {
				t.Error("diagnostic log lost")
			}
		})
	}
}
func TestNoImplicitTrainingScript(t *testing.T) {
	python := "python3"
	if runtime.GOOS == "windows" {
		python = "python"
	}
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("requires Python 3")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "train.sh"), []byte("echo ran > implicit"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, "-I", "-S", "-c", training.Supervisor, "legacy")
	cmd.Dir = dir
	if err := cmd.Run(); err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 44 {
		t.Fatal("expected a missing command to be rejected before launch")
	}
	if _, err := os.Stat(filepath.Join(dir, "implicit")); !os.IsNotExist(err) {
		t.Fatal("train.sh was run without a submitted command")
	}
}

func TestMissingOrForeignExitEvidence(t *testing.T) {
	for _, tc := range []struct {
		code int
		want string
	}{
		{0, "unknown"}, {43, "interrupted"}, {137, "interrupted"}, {45, "interrupted"},
	} {
		if got := training.Outcome(tc.code, false); got != tc.want {
			t.Fatalf("exit %d: got %s, want %s", tc.code, got, tc.want)
		}
	}
}

func TestBatchCannotOverwriteEarlierLog(t *testing.T) {
	python, err := exec.LookPath("python3")
	if runtime.GOOS == "windows" {
		python, err = exec.LookPath("python")
	}
	if err != nil {
		t.Skip("requires Python 3")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "batch.log")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, "-I", "-S", "-c", training.Supervisor, "batch", "", "echo reran > replay")
	cmd.Dir = dir
	if err := cmd.Run(); err == nil || cmd.ProcessState == nil || training.Outcome(cmd.ProcessState.ExitCode(), false) != "failed" {
		t.Fatal("duplicate launch was not rejected")
	}
	if _, err := os.Stat(filepath.Join(dir, "replay")); !os.IsNotExist(err) {
		t.Fatal("ran a batch twice")
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "original" {
		t.Fatal("clobbered earlier log")
	}
}
