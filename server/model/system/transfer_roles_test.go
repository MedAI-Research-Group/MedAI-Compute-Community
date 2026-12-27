package system

import (
	"slices"
	"testing"
)

func TestTransfersRequireMemberGrant(t *testing.T) {
	for _, method := range []string{"GET", "POST", "PUT"} {
		const path = "/instance/transfers"
		if !slices.Contains(MemberContainerAPIs(), [2]string{method, path}) || !AllowsMedAIComputeAPI(MedAIAdminAuthority, method, path) {
			t.Errorf("missing member or admin permission for %s %s", method, path)
		}
		for _, id := range []uint{MedAILegacyAuthority, MedAIMemberAuthority} {
			if AllowsMedAIComputeAPI(id, method, path) {
				t.Errorf("authority %d bypassed the member grant for %s", id, method)
			}
		}
	}
}
