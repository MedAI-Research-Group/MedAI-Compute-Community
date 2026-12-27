package instance

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSwitchExistingGPUImage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MEDAI_IMAGE_REPORT_DIR", dir)
	image := "sha256:" + strings.Repeat("a", 64)
	ctx := t.Context()
	queued := queueContext(ctx, 1, false)
	if err := checkSwitchImage(ctx, image, 1); err != nil {
		t.Fatalf("manual switch of a derived image: %v", err)
	}
	if err := checkSwitchImage(queued, image, 1); err == nil {
		t.Fatal("queue claim accepted a missing report")
	}
	t.Setenv("MEDAI_IMAGE_REPORT_DIR", filepath.Join(dir, "absent"))
	if err := checkSwitchImage(ctx, image, 1); err == nil {
		t.Fatal("accepted an unavailable report directory")
	}
	t.Setenv("MEDAI_IMAGE_REPORT_DIR", dir)
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, image[7:]+".json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("{")
	if err := checkSwitchImage(ctx, image, 1); err == nil {
		t.Fatal("accepted a corrupt report")
	}
	write(fmt.Sprintf(`{"digest":%q,"checkedAt":"2026-01-01T00:00:00Z","status":"failed","reason":"CUDA import"}`, image))
	if err := checkSwitchImage(ctx, image, 1); err == nil {
		t.Fatal("accepted a failed report")
	}
	write(fmt.Sprintf(`{"digest":%q,"checkedAt":"2026-01-01T00:00:00Z","status":"passed","nodeId":1,"python":"3.11","cuda":"12.4","pytorch":"2.5","monai":"1.4"}`, image))
	if err := checkSwitchImage(ctx, image, 2); err == nil {
		t.Fatal("accepted a report for another node")
	}
	if err := checkSwitchImage(queued, image, 1); err != nil {
		t.Fatal(err)
	}
}
