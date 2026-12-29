package integration

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

func checkHostDocker(t *testing.T, f fileFixture, source model.Instance) {
	if err := f.db.AutoMigrate(&model.HostGPUHold{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	const path = "test-host-gpu.sock"
	t.Setenv("MEDAI_HOST_GPU_SOCKET", path)
	go func() { defer close(done); service.RunHostGPUService(ctx) }()
	defer func() { cancel(); <-done }()
	call := func(action string) []model.HostGPUHold {
		t.Helper()
		conn, err := net.Dial("unix", path)
		for i := 0; i < 50 && err != nil; i++ {
			time.Sleep(20 * time.Millisecond)
			conn, err = net.Dial("unix", path)
		}
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		in := map[string]any{"Action": action, "Before": time.Now().UnixMilli(), "Devices": []string{demandDevice}, "Container": *source.ContainerId, "Samples": map[string]string{demandDevice: "free"}}
		if err = json.NewEncoder(conn).Encode(in); err != nil {
			t.Fatal(err)
		}
		var out struct {
			OK    bool
			Holds []model.HostGPUHold
		}
		if err = json.NewDecoder(conn).Decode(&out); err != nil || !out.OK {
			t.Fatal(action, err, out)
		}
		return out.Holds
	}
	if h := call("claim"); len(h) != 1 || h[0].Phase != "pending" {
		t.Fatal(h)
	}
	time.Sleep(10 * time.Millisecond)
	if h := call("sample"); len(h) != 1 || h[0].Phase != "waiting" || time.Until(h[0].Until) < 119*time.Minute {
		t.Fatal(h)
	}
	var next model.Instance
	if err := f.db.First(&next, source.ID).Error; err != nil || *next.ContainerId == *source.ContainerId || next.ProvisionedSpec.GpuCount != 0 {
		t.Fatal("source was not returned", err)
	}
	dockerOutput(t, "exec", *next.ContainerId, "sh", "-ec", "grep checkpoint /data/state && grep marker /tmp/environment.py")
	check := func(available int64, state string) {
		t.Helper()
		nodes, err := service.GPUInventory(ctx)
		for _, n := range nodes {
			if int64(n.ID) == *source.NodeId && n.Available == available && len(n.Cards) == 1 && n.Cards[0].State == state {
				return
			}
		}
		t.Fatal("unexpected host reservation", state, nodes, err)
	}
	check(0, "reserved")
	if h := call("release"); len(h) != 0 {
		t.Fatal(h)
	}
	check(1, "available")
}
