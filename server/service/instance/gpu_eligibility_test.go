package instance

import (
	"slices"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

func TestGPUSharingDeviceSelection(t *testing.T) {
	const contributor, peer = 11, 12
	// Enumerate the contributed devices first to simulate a PCI reorder.
	newNode := func() *nodeResources {
		r := &nodeResources{owners: make(map[string]model.GPUOwnership), holds: make(map[string]model.GPURecall)}
		for _, id := range []string{"E", "F", "G", "H", "A", "B", "C", "D"} {
			owner := uint(0)
			if id >= "E" {
				owner = contributor
			}
			r.owners[id] = model.GPUOwnership{UUID: id, OwnerID: owner}
			r.cards = append(r.cards, GPUCard{UUID: id, State: "available"})
		}
		return r
	}
	for _, tc := range []struct {
		name              string
		owner             uint
		borrow            bool
		busy, prior, want []string
	}{
		{"contributor rejects prior public binding", contributor, true, nil, []string{"A", "B"}, []string{"E", "F"}},
		{"prefer public to old loan", peer, true, nil, []string{"E", "F"}, []string{"A", "B"}},
		{"one short", peer, true, []string{"A", "B", "C"}, []string{"E", "F"}, []string{"D", "E"}},
		{"no partial allocation", peer, false, []string{"A", "B", "C"}, nil, nil},
		{"no public fallback", contributor, true, []string{"E", "F", "G", "H"}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newNode()
			for _, id := range tc.busy {
				r.card(id).State = "allocated"
			}
			r.forMember(tc.owner, tc.borrow)
			ids, err := selectSwitchDevices(r, instanceSpec{ResourceSpec: model.ResourceSpec{GpuCount: 2}}, tc.prior)
			if (err != nil) != (tc.want == nil) || !slices.Equal(ids, tc.want) {
				t.Fatalf("selected %v, want %v, err %v", ids, tc.want, err)
			}
		})
	}
	for _, owner := range []uint{contributor, peer} {
		r := newNode()
		r.holds["H"] = model.GPURecall{Status: "held", OwnerID: contributor}
		r.card("H").State = "held"
		r.holds["F"] = model.GPURecall{Status: "pending", OwnerID: contributor}
		delete(r.owners, "G") // newly installed hardware has not been assigned
		r.forMember(owner, true)
		want := []string{"H", "E"}
		if owner == peer {
			want = []string{"A", "B", "C", "D", "E"}
		}
		spec := instanceSpec{ResourceSpec: model.ResourceSpec{GpuCount: int64(len(want))}}
		if ids := r.chooseGPUDevices(spec); !slices.Equal(ids, want) || r.gpuSlots(spec) != spec.GpuCount {
			t.Fatalf("owner %d got %v, expected only %v", owner, ids, want)
		}
	}
}
