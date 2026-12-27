package integration

import (
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

func checkDockerActivity(t *testing.T, node *computenode.ComputeNode, tag string) {
	id := strings.TrimSpace(dockerOutput(t, "run", "-d", "--init", "--cap-drop", "ALL",
		"--network", "none", "--user", "1000001:1000001", "--entrypoint", "/bin/sleep", tag, "infinity"))
	t.Cleanup(func() { dockerOutput(t, "rm", "-f", id) })
	sample := func(busy bool) uint64 {
		t.Helper()
		stats, err := new(service.DockerService).GetContainerStats(t.Context(), node, id, false)
		if err != nil {
			t.Fatal(err)
		}
		s := service.SampleActivity(t.Context(), node, id, 0, stats)
		if s.Tasks == nil || *s.Tasks != busy || s.IO == nil || s.CPUTime == nil || s.GPUState != "none" {
			t.Fatalf("expected busy=%v, sample %+v", busy, s)
		}
		return *s.IO
	}
	baseline := sample(false)
	dockerOutput(t, "exec", id, "dd", "if=/dev/zero", "of=/tmp/activity", "bs=1M", "count=4", "conv=fsync")
	if sample(false) <= baseline {
		t.Fatal("write activity was missed")
	}
	dockerOutput(t, "exec", "-d", id, "python3", "-c", "import time; time.sleep(120)")
	sample(true)
}
