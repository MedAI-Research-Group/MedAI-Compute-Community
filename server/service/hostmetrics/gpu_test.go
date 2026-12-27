package hostmetrics

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGPUSnapshot(t *testing.T) {
	t.Setenv("MEDAI_GPU_INVENTORY_FILE", "")
	path := filepath.Join(t.TempDir(), "gpus.csv")
	t.Setenv("MEDAI_GPU_METRICS_FILE", path)
	noGPU := func() {
		t.Helper()
		if gpus := readGPUs(t.Context()); gpus == nil || len(gpus) != 0 {
			t.Fatalf("expected empty GPU list, got %+v", gpus)
		}
	}
	noGPU()
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("0, NVIDIA L20, 1024, 46068, 20, 28.75\n1, NVIDIA L20, 0, 46068, 0, 31\n2, NVIDIA L20, N/A, 46068, N/A, N/A\n")
	gpus := readGPUs(t.Context())
	if len(gpus) != 3 || gpus[0].Name != "NVIDIA L20" || *gpus[0].TemperatureC != 28.75 ||
		*gpus[1].TemperatureC != 31 || gpus[2].TemperatureC != nil || gpus[2].UtilizationPercent != nil {
		t.Fatalf("unexpected GPU sample: %+v", gpus)
	}
	past := time.Now().Add(-2 * MaxGPUSampleAge)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	noGPU()
	write("0, truncated\n")
	noGPU()
	write("0, NVIDIA L20, 12, 46068, 0, NaN\n")
	if got := readGPUs(t.Context()); len(got) != 1 || got[0].TemperatureC != nil {
		t.Fatal("non-finite temperature must not break JSON encoding")
	}
}

func TestGPUInventoryIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inventory.csv")
	t.Setenv("MEDAI_GPU_INVENTORY_FILE", path)
	t.Setenv("MEDAI_GPU_METRICS_FILE", path+".missing")
	id := "GPU-aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	if err := os.WriteFile(path, []byte("0, "+id+", NVIDIA L20, 1024, 46068, 20, 28.75, 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cards := readGPUs(t.Context())
	if len(cards) != 1 || cards[0].UUID != id || cards[0].Name != "NVIDIA L20" || *cards[0].TemperatureC != 28.75 || *cards[0].MemoryUsedMiB != 1024 {
		t.Fatalf("unexpected inventory: %+v", cards)
	}
	if data, err := json.Marshal(cards); err != nil || bytes.Contains(data, []byte(id)) {
		t.Fatalf("private device identity in public metrics: %s %v", data, err)
	}
	row := ", " + id + ", NVIDIA L20, 0, 46068, 0, 28.75, 0\n"
	if len(parseGPUs([]byte("0"+row+"1"+row), 8)) != 0 {
		t.Fatal("duplicate hardware identity")
	}
}
