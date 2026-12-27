package integration

import (
	"fmt"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
)

func TestGPUUsageScope(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, member := login(1)
	teacher, viewer := login(2)
	end := time.Date(2026, 2, 1, 16, 30, 0, 0, time.UTC) // Monday 00:30 Beijing
	a := model.GPUAllocation{OwnerID: owner, OwnerSubject: "medai-pulse:user:1", WorkspaceID: "1", InstanceID: f.id, NodeID: 1, Device: "GPU-fixture", StartedAt: end.Add(-time.Hour), ReleasedAt: &end}
	if err := f.db.Create(&a).Error; err != nil {
		t.Fatal(err)
	}
	a.ID, a.Device = 0, "GPU-second"
	if err := f.db.Create(&a).Error; err != nil {
		t.Fatal(err)
	}
	event := system.SysOperationRecord{ComputeEvent: system.ComputeEvent{OwnerID: owner, InstanceID: f.id, Action: "idle.stop", Result: "success"}, Body: "private-file", Resp: "private-log"}
	event.CreatedAt = end.Local()
	if err := f.db.Create(&event).Error; err != nil {
		t.Fatal(err)
	}
	const path = "/instance/gpuUsage"
	query := fmt.Sprintf("%s?period=custom&from=2026-02-02&to=2026-02-02&ownerId=%d", path, owner)
	var r struct {
		CardHours   float64
		Utilization *float64
	}
	expectFileResponse(t, f.call("GET", query, member, "", nil, nil), 0, &r)
	if r.CardHours != 1 || r.Utilization != nil {
		t.Fatal(r)
	}
	denied := func() {
		for _, suffix := range []string{"", "&export=true"} {
			expectFileResponse(t, f.call("GET", query+suffix, viewer, "", nil, nil), 7, nil)
		}
	}
	denied()
	body := map[string]any{"viewerId": teacher, "ownerId": owner, "grant": true}
	body["scope"] = "experiment"
	expectFileResponse(t, f.json("POST", path, f.admin, body), 0, nil)
	denied()
	body["scope"] = "report"
	expectFileResponse(t, f.json("POST", path, f.admin, body), 0, nil)
	expectFileResponse(t, f.call("GET", query, viewer, "", nil, nil), 0, &r)
	expectFileResponse(t, f.call("GET", query+"&workspaceId=8", viewer, "", nil, nil), 7, nil)
	expectFileResponse(t, f.call("GET", query+"&workspaceId=1&device=GPU-second", viewer, "", nil, nil), 0, &r)
	if r.CardHours != 0.5 || r.Utilization != nil {
		t.Fatal("device filter must preserve missing samples and clip to Monday", r)
	}
	event.ID = 0
	event.CreatedAt = end.Add(time.Second).Local()
	event.Result = "hidden-after-release"
	if err := f.db.Create(&event).Error; err != nil {
		t.Fatal(err)
	}
	a.InstanceID++
	for i, snapshot := range [][2]string{{"2", "medai-pulse:user:1"}, {"1", "medai-pulse:user:3"}, {"", ""}} {
		a.ID, a.Device, a.WorkspaceID, a.OwnerSubject = 0, fmt.Sprintf("hidden-%d", i), snapshot[0], snapshot[1]
		if err := f.db.Create(&a).Error; err != nil {
			t.Fatal(err)
		}
	}
	expectFileResponse(t, f.call("GET", query, viewer, "", nil, nil), 0, &r)
	if r.CardHours != 1 {
		t.Fatal("out-of-scope hours", r)
	}
	expectFileResponse(t, f.call("GET", query, member, "", nil, nil), 0, &r)
	if r.CardHours != 2.5 {
		t.Fatal("own history", r)
	}
	csv := f.call("GET", query+"&export=true", viewer, "", nil, nil)
	if strings.Contains(csv.Body.String(), "hidden-") || !strings.HasPrefix(csv.Header().Get("Content-Type"), "text/csv") || !strings.Contains(csv.Body.String(), "GPU-fixture") || !strings.Contains(csv.Body.String(), "GPU-second") || !strings.Contains(csv.Body.String(), "idle.stop") || strings.Contains(csv.Body.String(), "private-") {
		t.Fatal("invalid export")
	}
	body["grant"] = false
	expectFileResponse(t, f.json("POST", path, f.admin, body), 0, nil)
	denied()
	expectFileResponse(t, f.call("GET", path+"?mentor=true&export=true", viewer, "", nil, nil), 7, nil)
}
