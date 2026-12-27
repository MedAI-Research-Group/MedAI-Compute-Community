package instance

import (
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
)

func TestMemberContainerUsage(t *testing.T) {
	const address = "tcp://localhost:2376"
	const containerID = "usage-fixture"
	dockerAddress := address
	node := &computenode.ComputeNode{DockerAddress: &dockerAddress}
	t.Cleanup(func() { statsCache.Delete(cacheKey(address, containerID)) })
	at := time.Now()
	stats := &ContainerStats{CPUUsagePercentRaw: 225, MemoryUsage: 1 << 30, MemoryLimit: 4 << 30}
	rememberContainerStats(node, containerID, at, stats)
	usageAt := func(delay time.Duration) *MemberContainerUsage {
		return recentMemberContainerUsage(address, containerID, at.Add(delay))
	}
	if usage := usageAt(time.Second); usage == nil || usage.CPUCores != 2.25 || usage.MemoryBytes != 1<<30 || !usage.SampledAt.Equal(at) {
		t.Fatalf("incorrect container usage: %+v", usage)
	}
	if usage := usageAt(76 * time.Second); usage != nil {
		t.Fatalf("expired sample was shown: %+v", usage)
	}
	rememberContainerStats(node, containerID, at.Add(5*time.Second), nil)
	rememberContainerStats(node, containerID, at.Add(4*time.Second), stats)
	if usage := usageAt(6 * time.Second); usage != nil {
		t.Fatalf("late sample from before restart was shown: %+v", usage)
	}
	rememberContainerStats(node, containerID, at.Add(7*time.Second), stats)
	if usage := usageAt(8 * time.Second); usage == nil {
		t.Fatal("new sample after restart was ignored")
	}
}
