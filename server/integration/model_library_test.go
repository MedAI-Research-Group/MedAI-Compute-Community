package integration

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modeldelivery"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"github.com/google/uuid"
)

func TestModelLibrary(t *testing.T) {
	f := newFileFixture(t)
	root := t.TempDir()
	t.Setenv("EVAL_DATASETS_ROOT", root)
	t.Setenv("MEDAI_PROJECT_QUOTA", "0")
	login := f.memberLogin(t)
	owner, member := login(1)
	_, other := login(2)
	get := func(who string) []modellibrary.Model {
		t.Helper()
		var rows []modellibrary.Model
		expectFileResponse(t, f.call("GET", "/models", who, "", nil, nil), 0, &rows)
		return rows
	}
	if res := f.call("GET", "/models", "", "", nil, nil); res.Code != http.StatusUnauthorized {
		t.Fatal(res.Code)
	}
	if res := f.json("POST", "/models", member, map[string]bool{"verified": true}); res.Code != http.StatusNotFound {
		t.Fatal("client bypassed delivery")
	}
	if len(get(member)) != 0 {
		t.Fatal("non-empty catalog")
	}
	file := transfer.File{Path: "nested/weight.ckpt", Size: 3, Received: 3, SHA256: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}
	j := transfer.Job{OwnerID: owner, State: "verifying", Size: 3, Received: 3, ApprovedBy: 1,
		Request: transfer.Request{Kind: "model", Source: "local", Confirmed: true, Folder: true, Files: []transfer.File{file}, Name: "Synthetic", Visibility: "public", Version: "v1"}}
	if _, err := modeldelivery.Plan(t.Context(), &j); err == nil {
		t.Fatal("forged public target")
	}
	adminID, _ := f.tokenFor(t, system.MedAIAdminAuthority)
	direct := j.Request
	direct.Files = append([]transfer.File(nil), j.Files...)
	direct.Action, direct.Reason = "submit", "公共基线"
	if _, err := transfer.Action(t.Context(), owner, true, direct); err == nil {
		t.Fatal("forged administrator flag opened the public target")
	}
	publicJob, err := transfer.Action(t.Context(), adminID, true, direct)
	if err != nil || publicJob.State != "pending" || publicJob.Visibility != "public" || len(get(other)) != 0 {
		t.Fatal("administrator public transfer admission", publicJob, err)
	}
	if _, err = transfer.Action(t.Context(), adminID, true, transfer.Request{Action: "withdraw", ID: publicJob.ID}); err != nil {
		t.Fatal(err)
	}
	j.Visibility = "private"
	rec := transfer.Record{OwnerID: owner, Key: uuid.NewString(), State: j.State, Job: j}
	if err := f.db.Create(&rec).Error; err != nil {
		t.Fatal(err)
	}
	j.ID = rec.ID
	j.Destination, err = modeldelivery.Plan(t.Context(), &j)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, collectionDirectory, "private", fmt.Sprint(owner), j.Destination)
	if err = os.MkdirAll(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, file.Path), []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	rec.Job = j
	if err = f.db.Save(&rec).Error; err != nil {
		t.Fatal(err)
	}
	for _, alter := range []func(*transfer.Job){
		func(x *transfer.Job) { x.ApprovedBy = 0 }, func(x *transfer.Job) { x.Version = "v2" }, func(x *transfer.Job) { x.OwnerID++ }, func(x *transfer.Job) { x.Received-- }, func(x *transfer.Job) { x.State = "pending" },
	} {
		forged := j
		alter(&forged)
		if _, err = modeldelivery.Commit(t.Context(), &forged); err == nil {
			t.Fatal("forged receipt was accepted")
		}
	}
	id, err := modeldelivery.Commit(t.Context(), &j)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := modeldelivery.Commit(t.Context(), &j); err != nil || again != id {
		t.Fatal(again, err)
	}
	own := get(member)
	if len(own) != 1 || len(own[0].Versions) != 1 || own[0].Versions[0].ID != id || len(get(other)) != 0 || len(get(f.admin)) != 0 {
		t.Fatalf("incorrect scope %+v", own)
	}
	removal := map[string]any{"modelId": own[0].ID, "versionId": id, "confirm": true}
	// A lost response must not let deletion race receipt recovery, even for
	// the first upload whose request has no model ID yet.
	expectFileResponse(t, f.json("DELETE", "/models", member, removal), 7, nil)
	rec.Job.State, rec.State = "done", "done"
	if err := f.db.Save(&rec).Error; err != nil {
		t.Fatal(err)
	}
	review := map[string]any{"versionId": id}
	post := func(path, token string, body any, code int, dst any) {
		t.Helper()
		expectFileResponse(t, f.json("POST", "/models/reviews"+path, token, body), code, dst)
	}
	var r modellibrary.Review
	post("", other, review, 7, nil)
	post("", member, review, 0, &r)
	post("", member, review, 7, nil)
	if r.Status != "pending" || r.VersionID != id || r.License != "" || r.Purpose != "" || r.Restrictions != "" {
		t.Fatal("expected a pending version-only application")
	}
	if !get(member)[0].Versions[0].ReviewActive {
		t.Fatal("pending review did not protect the selected version")
	}
	expectFileResponse(t, f.json("DELETE", "/models", member, removal), 7, nil)
	url := fmt.Sprintf("/models/reviews/file?id=%d&path=%s", r.ID, file.Path)
	expectFileResponse(t, f.call("GET", url, other, "", nil, nil), 7, nil)
	if res := f.call("GET", url, f.admin, "", nil, nil); res.Body.String() != "abc" {
		t.Fatal(res.Body.String())
	}
	decision := map[string]any{"id": r.ID, "action": "reject", "reason": "请补充授权"}
	post("/decision", member, decision, 7, nil)
	post("/decision", f.admin, decision, 0, nil)
	expectFileResponse(t, f.call("GET", url, f.admin, "", nil, nil), 7, nil)
	if !strings.Contains(get(member)[0].Versions[0].ReviewReason, "授权") {
		t.Fatal("missing rejection reason")
	}
	post("", member, review, 0, &r)
	decision["id"], decision["action"] = r.ID, "approve"
	decision["background"] = true
	post("/decision", member, decision, 7, nil)
	post("/decision", f.admin, decision, 0, nil)
	post("/decision", f.admin, decision, 0, nil)
	url = fmt.Sprintf("/models/reviews/file?id=%d&path=%s", r.ID, file.Path)
	expectFileResponse(t, f.call("GET", url, f.admin, "", nil, nil), 7, nil)
	if get(member)[0].Versions[0].ReviewStatus != "publishing" || len(get(other)) != 0 {
		t.Fatal("background decision must only queue the reviewed version")
	}
	modellibrary.ProcessPublications(t.Context(), f.db, modeldelivery.WithPublicSpace)
	if len(get(other)) != 0 || get(member)[0].Versions[0].ReviewStatus != "failed" {
		t.Fatal("incomplete publication exposed")
	}
	decision["action"] = "terminate"
	post("/decision", f.admin, decision, 0, nil)
	next := j.Request
	next.Files = append([]transfer.File(nil), j.Files...)
	next.Action, next.Reason = "submit", "新版权重"
	next.ResourceID, next.Version = fmt.Sprint(own[0].ID), "v2"
	pending, err := transfer.Action(t.Context(), owner, false, next)
	if err != nil || pending.State != "pending" {
		t.Fatalf("append failed: %s %v", pending.State, err)
	}
	if _, err = transfer.Action(t.Context(), owner, false, next); err == nil {
		t.Fatal("accepted duplicate pending model version")
	}
	expectFileResponse(t, f.json("DELETE", "/models", member, removal), 7, nil)
	if _, err = transfer.Action(t.Context(), owner, false, transfer.Request{Action: "withdraw", ID: pending.ID}); err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.json("DELETE", "/models", other, removal), 7, nil)
	expectFileResponse(t, f.json("DELETE", "/models", member, removal), 0, nil)
	if len(get(member)) != 0 {
		t.Fatal("version was not deleted")
	}
	if _, err = modeldelivery.Commit(t.Context(), &j); err == nil {
		t.Fatal("old transfer recreated deleted version")
	}
	// A former member keeps read access after losing the self-service grant.
	legacyID, legacy := f.tokenFor(t, system.MedAILegacyAuthority)
	seedMountedWeight(t, f.db, legacyID, 501, 601, "retained")
	seedMountedWeight(t, f.db, 0, 502, 602, "public")
	removal["modelId"], removal["versionId"] = 501, 601
	expectFileResponse(t, f.json("DELETE", "/models", legacy, removal), 7, nil)
	review["versionId"] = 601
	post("", legacy, review, 7, nil)
	if len(get(legacy)) != 2 || len(get(other)) != 1 {
		t.Fatal("read-only account lost catalog access or shared a private model")
	}
}
