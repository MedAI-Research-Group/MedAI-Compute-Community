package instance

import (
	"slices"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

func TestSwitchPreviewReservesOnlyNetCapacity(t *testing.T) {
	old := switchPreviews
	defer func() { switchPreviews = old }()
	switchPreviews = map[uint]switchHold{5: {Owner: 3, Node: 1, Expires: time.Now().Add(time.Minute), Extra: amounts{CPU: 8, MemoryGiB: 16, GPU: 1}, Devices: []string{"B"}}}
	accounts := map[uint]*quotaAccount{3: {}}
	node := &nodeResources{cpu: 12, memory: 24, cards: []GPUCard{{UUID: "A", State: "allocated"}, {UUID: "B", State: "available"}}}
	nodes := map[int64]*nodeResources{1: node}
	reserveSwitchQuota(accounts, 5)
	reserveSwitchPreviews(nodes, 5)
	if accounts[3].Reserved != (amounts{}) || node.cpu != 12 || node.gpuSlots(instanceSpec{}) != 1 {
		t.Fatal("self double charged")
	}
	reserveSwitchQuota(accounts, 0)
	reserveSwitchPreviews(nodes, 0)
	if accounts[3].Reserved != (amounts{CPU: 8, MemoryGiB: 16, GPU: 1}) || node.cpu != 4 || node.memory != 8 || node.gpuSlots(instanceSpec{}) != 0 {
		t.Fatal("preview not held")
	}
}

func TestStoppedStartSelectsAnotherFreeGPU(t *testing.T) {
	node := &nodeResources{cards: []GPUCard{{UUID: "A", State: "allocated"}, {UUID: "B", State: "available"}}}
	spec := instanceSpec{ResourceSpec: model.ResourceSpec{GpuCount: 1}}
	ids, err := selectSwitchDevices(node, spec, []string{"A"})
	if err != nil || !slices.Equal(ids, []string{"B"}) {
		t.Fatal(ids, err)
	}
	node.cards[1].State = "external"
	if _, err = selectSwitchDevices(node, spec, []string{"A"}); err == nil {
		t.Fatal("external GPU assigned")
	}
}

func TestSwitchPresetAndExpiredReservation(t *testing.T) {
	name := "L20"
	node := &computenode.ComputeNode{GpuName: &name}
	for _, tc := range []struct{ cards, cpu, mem int64 }{{0, 4, 8}, {1, 12, 24}, {2, 24, 48}} {
		spec, err := switchPreset(model.ResourceSpec{SystemDiskGb: 50}, node, tc.cards)
		if err != nil || spec.CpuCores != tc.cpu || spec.MemoryGb != tc.mem || spec.GpuCount != tc.cards || spec.SystemDiskGb != 50 {
			t.Fatal(spec, err)
		}
	}
	old := switchPreviews
	defer func() { switchPreviews = old }()
	switchPreviews = map[uint]switchHold{1: {Owner: 1, Extra: amounts{GPU: 1}, Expires: time.Now().Add(-time.Second)}}
	accounts := map[uint]*quotaAccount{1: {}}
	reserveSwitchQuota(accounts, 0)
	if accounts[1].Reserved.GPU != 0 || len(switchPreviews) != 0 {
		t.Fatal("expired preview still reserved")
	}
}
