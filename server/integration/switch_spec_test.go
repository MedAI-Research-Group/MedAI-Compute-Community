package integration

import (
	"strings"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

func TestSwitchTerminalProtection(t *testing.T) {
	f := newContentionFixture(t, 1)
	f.free(t, 1)
	m := f.members[0]
	const route = "/instance/switchSpec"
	var report struct {
		Token         string
		IdleShells    int
		ForceRequired bool
		Processes     []struct {
			Name  string
			Count int
		}
	}
	setContainer := func(cid string) {
		if err := f.db.Model(&model.Instance{}).Where("id = ?", m.id).Updates(map[string]any{"container_id": cid, "container_status": "running"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	post := func(user, action, token string, force bool, code int) string {
		t.Helper()
		rec := f.json("POST", route, user, map[string]any{"instanceId": m.id, "action": action, "gpus": 1, "token": token, "force": force})
		if strings.Contains(rec.Body.String(), "private-marker") {
			t.Fatal("exposed command line")
		}
		report.Token = ""
		report.Processes = nil
		return expectFileResponse(t, rec, code, &report)
	}
	setContainer("switch-shell")
	post(m.token, "preview", "", false, 0)
	if report.IdleShells != 1 || report.ForceRequired || report.Token == "" {
		t.Fatal("idle terminal blocked")
	}
	post(m.token, "cancel", report.Token, false, 0)
	setContainer("switch-shell-busy")
	post(m.token, "preview", "", false, 7)
	if report.Token != "" || len(report.Processes) != 1 || report.Processes[0].Name != "python3" {
		t.Fatal("missing blocker details")
	}
	post(m.token, "preview", "", true, 7)
	post(f.admin, "preview", "", false, 0)
	if !report.ForceRequired || report.Token == "" || len(report.Processes) != 1 {
		t.Fatal("missing admin warning")
	}
	token := report.Token
	post(m.token, "confirm", token, true, 7)
	post(f.admin, "confirm", token, false, 7)
	post(f.admin, "confirm", token, true, 7)
	post(f.admin, "preview", "", false, 0)
	// The fake instance has no verified storage. Explicit consent should
	// reach the next safety check but must never skip it.
	if msg := post(f.admin, "confirm", report.Token, true, 7); !strings.Contains(msg, "工作目录运行身份未核实") {
		t.Fatalf("expected independent mount check, got %s", msg)
	}
	post(f.admin, "preview", "", false, 0)
	setContainer("switch-shell")
	if msg := post(f.admin, "confirm", report.Token, true, 7); !strings.Contains(msg, "重新预览") {
		t.Fatal(msg)
	}
	if err := f.db.Create(&model.TrainingRun{InstanceID: m.id, OwnerID: m.owner, Status: "running", Run: "protected"}).Error; err != nil {
		t.Fatal(err)
	}
	if msg := post(f.admin, "preview", "", false, 7); !strings.Contains(msg, "未结束的登记任务") {
		t.Fatal(msg)
	}
}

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
