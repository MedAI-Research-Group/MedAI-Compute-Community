package integration

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"

	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/google/uuid"
)

func TestOutputExperiments(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, _ := login(1)
	viewer, _ := login(2)
	now := time.Now()
	sub := "medai-pulse:user:1"
	run := uuid.NewString()
	for _, workspace := range []string{"7", "8", ""} {
		r := model.TrainingRun{OwnerID: owner, OwnerSubject: sub, Run: uuid.NewString(), Metadata: model.RunMetadata{WorkspaceID: workspace}, Status: "success", FinishedAt: &now}
		if workspace == "7" {
			r.Run = run
		}
		if err := f.db.Create(&r).Error; err != nil {
			t.Fatal(err)
		}
	}
	q := service.OutputQuery{Viewer: "medai-pulse:user:2", Owner: sub, Workspace: "7", ViewerVersion: 1, OwnerVersion: 1}
	grant := model.GPUReportGrant{ViewerID: viewer, OwnerID: owner}
	check := func(allowed bool) {
		t.Helper()
		rows, err := service.OutputExperiments(f.db, q)
		if allowed && (err != nil || len(rows) != 1 || rows[0].Run != run) || !allowed && (err == nil || len(rows) > 0) {
			t.Fatalf("%v %v", rows, err)
		}
	}
	if err := f.db.Create(&grant).Error; err != nil {
		t.Fatal(err)
	}
	check(false)
	for _, allow := range []bool{true, false} {
		if err := service.SetViewerGrant(f.db, viewer, grant, allow, uuid.NewString(), "experiment"); err != nil {
			t.Fatal(err)
		}
		check(allow)
		q.Runs = []string{run}
	}
	q.Viewer = sub
	check(true)
	body, _ := json.Marshal(q)
	for _, secret := range []string{"invalid", "disposable-resource-scope-test-secret"} {
		res := f.call("POST", "/base/sso/output-experiments", "", "application/json", strings.NewReader(string(body)), map[string]string{"X-MedAI-SSO-Secret": secret})
		if secret == "invalid" && res.Code != 403 || secret != "invalid" && (res.Code != 200 || !strings.Contains(res.Body.String(), run) || strings.Contains(res.Body.String(), "metadata")) {
			t.Fatal(res.Code, res.Body.String())
		}
	}
	q.Workspace = "9"
	if rows, err := service.OutputExperiments(f.db, q); err != nil || len(rows) != 0 {
		t.Fatalf("foreign snapshot returned: %v %v", rows, err)
	}
	q.Workspace = "7"
	q.OwnerVersion++
	check(false)
}
