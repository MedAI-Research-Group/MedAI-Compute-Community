package instance

import (
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"slices"
	"testing"
)

const cardA = "GPU-aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
const cardB = "GPU-bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"

func TestGPUDeviceReservations(t *testing.T) {
	spec := instanceSpec{ResourceSpec: model.ResourceSpec{GpuCount: 1}}
	for _, ids := range [][]string{{cardA, cardB}, {cardB, cardA}} {
		r := nodeResources{gpuCount: 2, cards: []GPUCard{{UUID: ids[0], State: "available"}, {UUID: ids[1], State: "available"}}}
		r.reserve(spec, []string{cardA})
		if r.gpuSlots(spec) != 1 || !slices.Equal(r.chooseGPUDevices(spec), []string{cardB}) || r.canBind(spec, []string{cardA}) {
			t.Fatalf("binding drift: %+v", r)
		}
		r.reserve(spec, []string{cardB})
		if r.gpuSlots(spec) != 0 {
			t.Fatal("double allocation")
		}
	}
}
func TestGPUInventory(t *testing.T) {
	sample := "0, " + cardA + ", NVIDIA L20, 0, 46068, 0, 32, 0\n1, " + cardB + ", NVIDIA L20, 200, 46068, 10, 43, 0\n"
	cards, err := parseGPUCards(sample)
	if err != nil || len(cards) != 2 || cards[1].State != "external" {
		t.Fatalf("%+v %v", cards, err)
	}
	if _, err := parseGPUCards(sample + sample); err == nil {
		t.Fatal("duplicate device")
	}
	r := nodeResources{gpuCount: 2, cards: cards}
	r.reserve(instanceSpec{ResourceSpec: model.ResourceSpec{GpuCount: 1}}, []string{"0"})
	if r.gpuSlots(instanceSpec{}) != 0 {
		t.Fatal("unverified index released")
	}
}
