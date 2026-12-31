package instance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInventoryMetadata(t *testing.T) {
	r := InstanceInventory{}
	for _, name := range []string{"/data/.local/bad-2.dist-info", "/datasets/a-1.dist-info", "/models/b-1.dist-info", "/tmp/.ssh/c-2.dist-info", "/tmp/../d-4.dist-info", "/tmp/index-https:token.dist-info", "/tmp/file"} {
		r.addChange(name, false)
	}
	r.addChange("/tmp/env/Some_lib-1.2+cu124.dist-info/METADATA", false)
	r.addChange("/opt/old-1.dist-info", true)
	if len(r.Packages) != 1 || r.Packages[0].Name != "some-lib" || r.Packages[0].Version != "1.2+cu124" || len(r.Removed) != 1 || r.Removed[0] != "old==1" {
		t.Fatal(r)
	}
	dir := t.TempDir()
	t.Setenv("MEDAI_IMAGE_REPORT_DIR", dir)
	digest := "sha256:" + strings.Repeat("b", 64)
	im := InventoryImage{Digest: digest}
	for _, d := range []string{"wrong", digest} {
		data := []byte(`{"digest":"` + d + `","entries":["torch-2.5.1.dist-info"]}`)
		if err := os.WriteFile(filepath.Join(dir, digest[7:]+".packages.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		im.loadIndex()
		if im.Indexed != (d == digest) {
			t.Fatal(im)
		}
	}
}
