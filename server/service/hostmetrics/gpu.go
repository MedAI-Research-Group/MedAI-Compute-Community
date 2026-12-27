package hostmetrics

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const MaxGPUSampleAge = 15 * time.Second

type GPU struct {
	UUID               string   `json:"-"`
	Index              int      `json:"index"`
	Name               string   `json:"name"`
	MemoryUsedMiB      *int     `json:"memoryUsedMiB"`
	MemoryTotalMiB     *int     `json:"memoryTotalMiB"`
	UtilizationPercent *int     `json:"utilizationPercent"`
	TemperatureC       *float64 `json:"temperatureC"`
}

func readGPUs(ctx context.Context) []GPU {
	// Read identity and telemetry from the same sample. Indices can change
	// after a restart. Legacy six-column telemetry has no reliable identity.
	if path := os.Getenv("MEDAI_GPU_INVENTORY_FILE"); path != "" {
		if out, err := gpuSampleFile(path); err == nil {
			if cards := parseGPUs(out, 8); len(cards) > 0 {
				return cards
			}
		}
	}
	out, err := gpuSample(ctx)
	if err != nil {
		return []GPU{}
	}
	return parseGPUs(out, 6)
}

func parseGPUs(out []byte, fields int) []GPU {
	gpus := make([]GPU, 0)
	reader := csv.NewReader(bytes.NewReader(out))
	reader.TrimLeadingSpace = true
	reader.FieldsPerRecord = fields
	rows, err := reader.ReadAll()
	if err != nil {
		return gpus
	}
	indices, devices := map[int]bool{}, map[string]bool{}
	for _, row := range rows {
		index := optionalInt(row[0])
		if index == nil || *index < 0 || indices[*index] {
			return []GPU{}
		}
		indices[*index] = true
		var id string
		if fields == 8 {
			id = row[1]
			if id == "" || devices[id] || *index >= len(rows) {
				return []GPU{}
			}
			devices[id] = true
			row = row[1:]
		}
		gpus = append(gpus, GPU{
			Index: *index, UUID: id, Name: strings.TrimSpace(row[1]),
			MemoryUsedMiB: optionalInt(row[2]), MemoryTotalMiB: optionalInt(row[3]),
			UtilizationPercent: optionalInt(row[4]), TemperatureC: optionalTemperature(row[5]),
		})
	}
	return gpus
}

func gpuSample(ctx context.Context) ([]byte, error) {
	// A service running with PrivateDevices can consume an atomic snapshot
	// without access to the host GPU devices. Never reuse a stalled sample.
	if path := os.Getenv("MEDAI_GPU_METRICS_FILE"); path != "" {
		return gpuSampleFile(path)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "nvidia-smi",
		"--query-gpu=index,name,memory.used,memory.total,utilization.gpu,temperature.gpu",
		"--format=csv,noheader,nounits").Output()
}

func gpuSampleFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if age := time.Since(info.ModTime()); age < 0 || age > MaxGPUSampleAge || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return nil, fmt.Errorf("invalid or stale GPU metrics file")
	}
	return io.ReadAll(f)
}

func optionalTemperature(field string) *float64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(field), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

func optionalInt(field string) *int {
	value, err := strconv.Atoi(strings.TrimSpace(field))
	if err != nil {
		return nil
	}
	return &value
}
