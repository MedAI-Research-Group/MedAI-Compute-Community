package integration

import (
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"testing"
)

func TestSwitchSpecRequiresOwnerAndLiveConfirmation(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, token := login(1)
	_, other := login(2)
	inst := model.Instance{UserId: ptr(int64(owner)), ContainerId: ptr("old"), ContainerStatus: ptr("running"), ProvisionedSpec: &model.ResourceSpec{CpuCores: 4, MemoryGb: 8}}
	if err := f.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		actor, action string
		gpu           any
	}{
		{other, "preview", 1}, {token, "confirm", 1}, {token, "cancel", 1}, {token, "confirm", 0}, {token, "preview", nil}, {token, "preview", 3}, {token, "preview", -1}, {token, "force", 1},
	} {
		body := map[string]any{"instanceId": inst.ID, "gpus": tc.gpu, "action": tc.action, "token": "expired"}
		expectFileResponse(t, f.json("POST", "/instance/switchSpec", tc.actor, body), 7, nil)
	}
}
