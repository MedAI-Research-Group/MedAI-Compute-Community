package integration

import (
	"fmt"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

func TestTrainingProgressScope(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, _ := login(1)
	teacher, viewer := login(2)
	const path = "/instance/gpuUsage"
	grant := map[string]any{"viewerId": teacher, "ownerId": owner, "grant": true}
	expectFileResponse(t, f.json("POST", path, f.admin, grant), 0, nil)
	end := time.Date(2026, 2, 1, 16, 30, 0, 0, time.UTC)
	start := end.Add(-time.Hour)
	add := func(run, status, workspace, subject, direction string, finished *time.Time) {
		r := model.TrainingRun{Run: run, OwnerID: owner, OwnerSubject: subject, Status: status, StartedAt: &start, FinishedAt: finished, NodeID: 2, LaunchDevices: []string{"GPU-A", "GPU-B"}, Result: "private-log", Project: "private-path", Metadata: model.RunMetadata{Direction: direction, DirectionID: "d", WorkspaceID: workspace}}
		if err := f.db.Create(&r).Error; err != nil {
			t.Fatal(err)
		}
	}
	const sub = "medai-pulse:user:1"
	add("first", "failed", "1", sub, "影像", &end)
	add("retry", "success", "1", sub, "文本", &end)
	add("current", "running", "1", sub, "", nil)
	add("check", "unknown", "1", sub, "", nil)
	add("cancel", "cancelled", "1", sub, "影像", &end)
	add("stop", "interrupted", "1", sub, "影像", &end)
	add("private-old", "success", "1", sub, "影像", &start)
	add("private-group", "success", "2", sub, "影像", &end)
	add("private-legacy", "success", "", sub, "影像", &end)
	add("private-sub", "success", "1", "medai-pulse:user:3", "影像", &end)
	query := fmt.Sprintf("%s?period=custom&from=2026-02-02&to=2026-02-02&ownerId=%d", path, owner)
	var report service.GPUReport
	response := f.call("GET", query, viewer, "", nil, nil)
	expectFileResponse(t, response, 0, &report)
	if strings.Contains(response.Body.String(), "private-") || report.Training == nil || len(report.Training.Runs) != 6 || len(report.Training.Groups) != 3 {
		t.Fatal(response.Body.String())
	}
	totals := report.Training.Total
	if totals.Running != 1 || totals.Unknown != 1 || totals.Success != 1 || totals.Failed != 1 || totals.Cancelled != 1 || totals.Interrupted != 1 {
		t.Fatal(totals)
	}
	query += "&direction=%E5%BD%B1%E5%83%8F&device=GPU-B&nodeId=2"
	expectFileResponse(t, f.call("GET", query, viewer, "", nil, nil), 0, &report)
	if len(report.Training.Runs) != 3 || report.Training.Total.CardHours != 1.5 {
		t.Fatal(report.Training)
	}
	csv := f.call("GET", query+"&export=true", viewer, "", nil, nil).Body.String()
	if !strings.Contains(csv, "first") || !strings.Contains(csv, "影像") || strings.Contains(csv, "private-") || strings.Contains(csv, "retry") {
		t.Fatal(csv)
	}
	boundary := end.Add(-30 * time.Minute)
	add("midnight", "success", "1", sub, "影像", &boundary)
	previous := strings.ReplaceAll(query, "2026-02-02", "2026-02-01")
	var prior service.GPUReport
	expectFileResponse(t, f.call("GET", previous, viewer, "", nil, nil), 0, &prior)
	// The zero-duration private-old run finished on Sunday. The other
	// four runs used GPU-B for half an hour each before Monday, but none
	// finished in the prior week (including midnight at the upper bound).
	if prior.Training == nil || len(prior.Training.Groups) != 1 || len(prior.Training.Runs) != 5 ||
		prior.Training.Total != (service.TrainingTotals{Success: 1, CardHours: 2}) ||
		prior.Training.Groups[0] != (service.TrainingTotals{Direction: "影像", Success: 1, CardHours: 2}) {
		t.Fatalf("wrong prior-week hours or completions: %+v", prior.Training)
	}
	want := map[string]float64{"private-old": 0, "first": .5, "cancel": .5, "stop": .5, "midnight": .5}
	for _, row := range prior.Training.Runs {
		hours, ok := want[row.Run]
		if !ok || row.CardHours == nil || *row.CardHours != hours || (row.Status == "成功") != (row.Run == "private-old") {
			t.Fatalf("wrong prior-week row: %+v", row)
		}
		delete(want, row.Run)
	}
	var next service.GPUReport
	expectFileResponse(t, f.call("GET", query, viewer, "", nil, nil), 0, &next)
	if next.Training.Total.Success != 1 || next.Training.Total.CardHours != 1.5 {
		t.Fatal(next.Training)
	}
	grant["grant"] = false
	expectFileResponse(t, f.json("POST", path, f.admin, grant), 0, nil)
	expectFileResponse(t, f.call("GET", query+"&export=true", viewer, "", nil, nil), 7, nil)
}
