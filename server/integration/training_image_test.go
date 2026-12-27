package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
)

func TestTrainingImageSelection(t *testing.T) {
	f := newFileFixture(t)
	_, member := f.memberLogin(t)(1)
	dir := t.TempDir()
	t.Setenv("MEDAI_IMAGE_REPORT_DIR", dir)
	hex := strings.Repeat("a", 64)
	digest := "sha256:" + hex
	for _, row := range []imageregistry.ImageRegistry{
		{Name: ptr("CPU"), Address: ptr("medai/python:3.12-slim"), IsOnShelf: ptr(true)},
		{Name: ptr("MONAI"), Address: &digest, IsOnShelf: ptr(true)},
		{Name: ptr("removed"), Address: &digest, IsOnShelf: ptr(false)},
	} {
		if err := f.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	options := func(want int) {
		t.Helper()
		var data struct {
			ImageID []struct {
				Label        string
				Verification imageregistry.Verification
			}
		}
		expectFileResponse(t, f.call("GET", "/instance/getInstanceDataSource", member, "", nil, nil), 0, &data)
		if len(data.ImageID) != want || data.ImageID[0].Label != "CPU" || (want == 2 && (data.ImageID[1].Label != "MONAI" || data.ImageID[1].Verification.Digest != digest)) {
			t.Fatalf("unexpected options: %+v", data)
		}
	}
	options(1)
	path := filepath.Join(dir, hex+".json")
	body := `{"digest":"` + digest + `","nodeId":1,"python":"3.11.10","cuda":"12.4","pytorch":"2.5.1+cu124","monai":"1.4.0","checkedAt":"2026-01-01T00:00:00Z","status":"passed"}`
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	options(2)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	options(1)
}
