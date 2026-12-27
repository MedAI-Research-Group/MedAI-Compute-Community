package instance

import "testing"

func TestManualGPUIsolationPreservesAllocation(t *testing.T) {
	for _, state := range []string{"available", "allocated", "reserved", "external"} {
		c := GPUCard{State: state, Verification: "passed", Engine: true}
		ApplyGPUControl(&c, true, "", "maintenance")
		if c.Engine || !c.Isolated || c.IsolationReason != "maintenance" || state == "available" && c.State != "isolated" || state != "available" && c.State != state {
			t.Fatal(c)
		}
	}
}
