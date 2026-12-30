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
	if msg := post(f.admin, "preview", "", false, 7); !strings.Contains(msg, "未结束的训练任务") {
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

func TestCustomSwitchBindsComputeSizeAndPowerState(t *testing.T) {
	f := newContentionFixture(t, 1)
	m := f.members[0]
	const route = "/instance/switchSpec"
	body := map[string]any{"instanceId": m.id, "action": "preview", "gpus": 0, "cpuCores": 6}
	var preview struct {
		Token   string
		Target  model.ResourceSpec
		Running bool
	}
	post := func(code int) {
		t.Helper()
		expectFileResponse(t, f.json("POST", route, m.token, body), code, &preview)
	}
	post(7) // Missing memory.
	body["memoryGb"] = 0
	post(7)
	body["memoryGb"] = 25
	post(7) // Over quota.
	body["memoryGb"] = 11
	body["gpus"] = 1
	post(7) // A custom launch requires exact devices.
	body["gpus"] = 0
	post(0) // No GPU available.
	if preview.Token == "" || preview.Running || preview.Target.CpuCores != 6 || preview.Target.MemoryGb != 11 ||
		preview.Target.GpuCount != 0 || preview.Target.SystemDiskGb != 20 {
		t.Fatalf("unexpected custom preview: %+v", preview)
	}
	body["action"], body["token"], body["cpuCores"] = "confirm", preview.Token, 7
	post(7)
	body["action"], body["cpuCores"] = "preview", 6
	body["switchRunning"] = true
	post(7) // A live switch cannot start an already stopped instance.
	delete(body, "switchRunning")
	if err := f.db.Model(&model.Instance{}).Where("id = ?", m.id).Updates(map[string]any{"container_id": "switch-shell", "container_status": "running"}).Error; err != nil {
		t.Fatal(err)
	}
	post(7)
	body["switchRunning"] = true
	post(0)
	if !preview.Running || preview.Token == "" || preview.Target.CpuCores != 6 || preview.Target.MemoryGb != 11 {
		t.Fatalf("unexpected live preview: %+v", preview)
	}
	body["action"], body["token"], body["memoryGb"] = "confirm", preview.Token, 12
	post(7)
	body["action"], body["memoryGb"] = "preview", 11
	if err := f.db.Model(&model.Instance{}).Where("id = ?", m.id).Update("container_id", "switch-shell-busy").Error; err != nil {
		t.Fatal(err)
	}
	post(7) // Custom sizing cannot bypass process protection.
}
