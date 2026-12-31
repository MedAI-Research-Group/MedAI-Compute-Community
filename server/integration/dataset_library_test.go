package integration

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/datasetlibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"github.com/google/uuid"
)

func (f fileFixture) testDatasetLibrary(t *testing.T) {
	t.Setenv("EVAL_DATASETS_ROOT", t.TempDir())
	login := f.memberLogin(t)
	owner, member := login(1)
	_, other := login(2)
	var library struct {
		Datasets, Reviews, Tasks []any
	}
	const endpoint = "/instance/datasetLibrary"
	for _, visibility := range []string{"private", "public"} {
		expectFileResponse(t, f.call("GET", endpoint+"?visibility="+visibility, member, "", nil, nil), 0, &library)
		if library.Datasets == nil || len(library.Datasets)+len(library.Reviews)+len(library.Tasks) != 0 {
			t.Fatalf("expected an empty library, got %+v", library)
		}
	}
	expectFileResponse(t, f.call("GET", endpoint+"?visibility=private&visibility=public", member, "", nil, nil), 7, nil)
	if forged := f.json("POST", endpoint, member, map[string]any{"approved": true, "status": "verified"}); forged.Code != 404 {
		t.Fatal("dataset delivery must not have a browser endpoint")
	}
	for _, op := range [][2]string{{"mkdir", "POST"}, {"create", "POST"}, {"upload", "POST"}, {"content", "PUT"}, {"rename", "POST"}} {
		msg := expectFileResponse(t, f.json(op[1], datasetScopeFiles(op[0], "private", ""), member, map[string]string{"path": "synthetic", "target": "moved"}), 7, nil)
		if !strings.Contains(msg, "传输中心") {
			t.Fatalf("%s should redirect to the approval flow: %s", op[0], msg)
		}
	}
	j := f.verifiedDataset(t, owner, "", "1", "abc")
	file := filepath.Join(os.Getenv("EVAL_DATASETS_ROOT"), collectionDirectory, "private", fmt.Sprint(owner), j.Destination, "scans/a.txt")
	if err := os.WriteFile(file, []byte("scansxyz"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := datasetlibrary.Commit(t.Context(), &j); err == nil {
		t.Fatal("same-size substitution accepted")
	}
	expectFileResponse(t, f.call("GET", endpoint+"?visibility=private", member, "", nil, nil), 0, &library)
	if len(library.Datasets) > 0 {
		t.Fatal("failed registration was visible")
	}
	if err := os.WriteFile(file, []byte("scansabc"), 0600); err != nil {
		t.Fatal(err)
	}
	forgery := j
	forgery.Name = "someone else's data"
	if _, err := datasetlibrary.Commit(t.Context(), &forgery); err == nil {
		t.Fatal("accepted changed target")
	}
	id, err := datasetlibrary.Commit(t.Context(), &j)
	if err != nil || id == 0 {
		t.Fatal(id, err)
	}
	if replay, err := datasetlibrary.Commit(t.Context(), &j); err != nil || replay != id {
		t.Fatal(replay, err)
	}
	var result datasetlibrary.Library
	expectFileResponse(t, f.call("GET", endpoint+"?visibility=private", member, "", nil, nil), 0, &result)
	if len(result.Datasets) != 1 || len(result.Datasets[0].Versions) != 1 || result.Datasets[0].Versions[0].FileCount != 2 {
		t.Fatalf("lost nested files: %+v", result)
	}
	expectFileResponse(t, f.call("GET", endpoint+"?visibility=private", other, "", nil, nil), 0, &library)
	if len(library.Datasets) > 0 || len(library.Tasks) > 0 {
		t.Fatal("private library leaked to another member")
	}
	var account system.SysUser
	if err := f.db.Select("username").First(&account, owner).Error; err != nil {
		t.Fatal(err)
	}
	var catalog datasetlibrary.Library
	expectFileResponse(t, f.call("GET", endpoint+"?visibility=private", f.admin, "", nil, nil), 0, &catalog)
	if len(catalog.Datasets) != 1 || len(catalog.Tasks) != 0 || catalog.Quota.DatasetUsed != 0 {
		t.Fatalf("unexpected admin catalog or personal usage: %+v", catalog)
	}
	entry := catalog.Datasets[0]
	if !entry.OtherOwner || entry.OwnerLabel != account.Username || entry.Name != j.Name || len(entry.Versions) != 1 {
		t.Fatalf("missing private dataset metadata: %+v", entry)
	}
	version := entry.Versions[0]
	if version.ID != id || version.FileCount != 2 || version.Number != 1 || version.Size != result.Datasets[0].Versions[0].Size ||
		version.Reference != "" || version.Target != "" || version.Digest != "" || len(version.Mounts) != 0 {
		t.Fatalf("unexpected private version metadata: %+v", version)
	}
	if result.Datasets[0].OtherOwner || result.Datasets[0].Versions[0].Reference == "" {
		t.Fatal("owner lost private dataset access")
	}
	for _, dir := range []string{"scans", "labels"} {
		raw := datasetScopeFiles("raw", "private", dir+"/a.txt") + fmt.Sprintf("&versionId=%d", id)
		if got := f.call("GET", raw, member, "", nil, nil).Body.String(); got != dir+"abc" {
			t.Fatalf("wrong file: %q", got)
		}
		expectFileResponse(t, f.call("GET", raw, other, "", nil, nil), 7, nil)
		expectFileResponse(t, f.call("GET", raw, f.admin, "", nil, nil), 7, nil)
		expectFileResponse(t, f.json("DELETE", datasetScopeFiles("delete", "private", "")+fmt.Sprintf("&versionId=%d", id), member, map[string]string{"path": dir}), 7, nil)
	}
	duplicate := j
	duplicate.ID = 0
	if _, err := datasetlibrary.Plan(t.Context(), &duplicate); err == nil {
		t.Fatal("duplicate name accepted")
	}
	datasetID := result.Datasets[0].ID
	impactRoute := fmt.Sprintf("/instance/datasetImpact?datasetId=%d&versionId=%d", datasetID, id)
	var impact datasetlibrary.Impact
	expectFileResponse(t, f.call("GET", impactRoute, other, "", nil, nil), 7, nil)
	expectFileResponse(t, f.call("GET", impactRoute, f.admin, "", nil, nil), 7, nil)
	// The initial transfer has no resourceId. Its unacknowledged receipt
	// alone must protect the version, even before a review or mount exists.
	expectFileResponse(t, f.call("GET", impactRoute, member, "", nil, nil), 0, &impact)
	if impact.Transfers != 1 || impact.Mounts != 0 || impact.Reviews != 0 || impact.Confirmation == "" {
		t.Fatalf("lost the delivering transfer: %+v", impact)
	}
	expectFileResponse(t, f.json("DELETE", endpoint, member, map[string]any{"datasetId": datasetID, "versionId": id, "confirmation": impact.Confirmation}), 7, nil)
	j.State = "done"
	if err := f.db.Model(&transfer.Record{ID: j.ID}).Select("State", "Job").Updates(transfer.Record{State: j.State, Job: j}).Error; err != nil {
		t.Fatal(err)
	}
	const reviewRoute = "/instance/datasetReview"
	application := map[string]any{"versionId": id, "source": "generated", "license": "CC0", "purpose": "test", "restrictions": "none"}
	var review struct {
		ID             uint
		Status, Reason string
	}
	expectFileResponse(t, f.json("POST", reviewRoute, other, application), 7, nil)
	expectFileResponse(t, f.json("POST", reviewRoute, member, application), 0, &review)
	const inbox = "/instance/resourceApprovals"
	expectFileResponse(t, f.call("GET", inbox, member, "", nil, nil), 7, nil)
	var approvals []struct {
		Kind           string
		ID, ResourceID uint
	}
	expectFileResponse(t, f.call("GET", inbox, f.admin, "", nil, nil), 0, &approvals)
	found := false
	for _, a := range approvals {
		if a.Kind == "dataset" && a.ID == review.ID && a.ResourceID == datasetID {
			found = true
		}
	}
	if !found {
		t.Fatalf("pending dataset absent from administrator inbox: %+v", approvals)
	}
	raw := datasetScopeFiles("raw", "private", "labels/a.txt") + fmt.Sprintf("&versionId=%d&reviewId=%d", id, review.ID)
	preview := f.call("GET", raw, f.admin, "", nil, nil)
	if got := preview.Body.String(); got != "labelsabc" {
		t.Fatal(got)
	}
	checkAudit := func(requestID, action string) {
		t.Helper()
		query := "/hostSystem/audit?action=" + action + "&requestId=" + requestID
		var events struct {
			List []struct {
				OwnerID        uint
				Target, Result string
			}
		}
		history := f.call("GET", query, f.admin, "", nil, nil)
		expectFileResponse(t, history, 0, &events)
		if len(events.List) != 1 || events.List[0].OwnerID != owner || events.List[0].Result != "success" || !strings.Contains(events.List[0].Target, fmt.Sprintf("/version/%d", id)) || strings.Contains(history.Body.String(), "a.txt") || strings.Contains(history.Body.String(), "documentation") {
			t.Fatal(history.Body.String())
		}
		expectFileResponse(t, f.call("GET", query, member, "", nil, nil), 7, nil)
	}
	checkAudit(preview.Header().Get("X-Request-ID"), "dataset.access")
	expectFileResponse(t, f.call("GET", raw+"&download=true", f.admin, "", nil, nil), 7, nil)
	reject := map[string]any{"id": review.ID, "action": "reject", "reason": "missing documentation"}
	expectFileResponse(t, f.json("PUT", reviewRoute, other, reject), 7, nil)
	decision := f.json("PUT", reviewRoute, f.admin, reject)
	expectFileResponse(t, decision, 0, &review)
	checkAudit(decision.Header().Get("X-Request-ID"), "dataset.review")
	if review.Status != "rejected" || review.Reason != "missing documentation" {
		t.Fatal(review)
	}
	expectFileResponse(t, f.call("GET", raw, f.admin, "", nil, nil), 7, nil)
	expectFileResponse(t, f.json("POST", reviewRoute, member, application), 0, &review)
	t.Setenv("MEDAI_PROJECT_QUOTA", "")
	for _, action := range []string{"approve", "retry"} {
		expectFileResponse(t, f.json("PUT", reviewRoute, f.admin, map[string]any{"id": review.ID, "action": action}), 7, nil)
		expectFileResponse(t, f.call("GET", endpoint+"?visibility=public", other, "", nil, nil), 0, &library)
		if len(library.Datasets) != 0 {
			t.Fatal("failed publication made a version public")
		}
		expectFileResponse(t, f.call("GET", impactRoute, member, "", nil, nil), 0, &impact)
		if impact.Reviews != 1 || impact.Versions != 1 || impact.Size != 17 {
			t.Fatal(impact)
		}
		expectFileResponse(t, f.json("DELETE", endpoint, member, map[string]any{"datasetId": datasetID, "versionId": id, "confirmation": impact.Confirmation}), 7, nil)
	}
	expectFileResponse(t, f.json("PUT", reviewRoute, f.admin, map[string]any{"id": review.ID, "action": "cancel", "reason": "quota"}), 0, &review)
	if review.Status != "cancelled" {
		t.Fatal(review)
	}
	expectFileResponse(t, f.call("GET", impactRoute, member, "", nil, nil), 0, &impact)
	if impact.Reviews != 0 || impact.Transfers != 0 || impact.Confirmation == "" {
		t.Fatal(impact)
	}
	remove := map[string]any{"datasetId": datasetID, "versionId": id, "confirmation": impact.Confirmation}
	expectFileResponse(t, f.json("DELETE", endpoint, other, remove), 7, nil)
	// The impact preview must not authorize deletion if an instance was
	// attached in the meantime, even if the instance has since stopped.
	ref := result.Datasets[0].Versions[0].Reference
	stopped := model.Instance{UserId: ptr(int64(owner)), ContainerStatus: ptr("exited"), MountedDatasets: []string{ref}}
	if err := filemanager.WithDatasetDirectories(owner, false, stopped.MountedDatasets, func(bindings []model.DatasetMount) error {
		stopped.DatasetMounts = bindings
		return f.db.Create(&stopped).Error
	}); err != nil {
		t.Fatal(err)
	}
	expectFileResponse(t, f.json("DELETE", endpoint, member, remove), 7, nil)
	expectFileResponse(t, f.call("GET", impactRoute, member, "", nil, nil), 0, &impact)
	if impact.Mounts != 1 {
		t.Fatal(impact)
	}
	if err := f.db.Delete(&stopped).Error; err != nil {
		t.Fatal(err)
	}
	pending := j.Request
	pending.Action, pending.ResourceID, pending.Version = "submit", fmt.Sprint(datasetID), "2"
	var task transfer.Job
	expectFileResponse(t, f.json("POST", "/instance/transfers", member, pending), 0, &task)
	expectFileResponse(t, f.json("POST", "/instance/transfers", member, pending), 7, nil)
	expectFileResponse(t, f.json("DELETE", endpoint, member, remove), 7, nil)
	expectFileResponse(t, f.json("POST", "/instance/transfers", member, map[string]any{"id": task.ID, "action": "withdraw"}), 0, nil)
	expectFileResponse(t, f.json("DELETE", endpoint, member, remove), 0, nil)
	expectFileResponse(t, f.call("GET", endpoint+"?visibility=private", member, "", nil, nil), 0, &library)
	if len(library.Datasets) != 0 {
		t.Fatal("deleted dataset still visible")
	}
	if _, err := datasetlibrary.Commit(t.Context(), &j); err == nil {
		t.Fatal("replayed a deleted version")
	}
}

// Provide a synthetic approved hand-off from the transfer center. No public
// endpoint accepts a manifest or an approval in place of this receipt.
func (f fileFixture) verifiedDataset(t *testing.T, owner uint, resource, version, body string) transfer.Job {
	t.Helper()
	r := transfer.Record{Key: uuid.NewString(), OwnerID: owner, State: "verifying"}
	j := &r.Job
	j.Request = transfer.Request{Kind: "dataset", Source: "local", Name: "Synthetic", ResourceID: resource, Version: version, Visibility: "private", Confirmed: true, Folder: true, Reason: "test"}
	j.OwnerID, j.ApprovedBy, j.State = owner, 1, r.State
	if err := f.db.Create(&r).Error; err != nil {
		t.Fatal(err)
	}
	j.ID = r.ID
	destination, err := datasetlibrary.Plan(t.Context(), j)
	if err != nil {
		t.Fatal(err)
	}
	j.Destination = destination
	for _, dir := range []string{"scans", "labels"} {
		data := []byte(dir + body)
		name := dir + "/a.txt"
		target := filepath.Join(os.Getenv("EVAL_DATASETS_ROOT"), collectionDirectory, "private", fmt.Sprint(owner), destination, name)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, data, 0600); err != nil {
			t.Fatal(err)
		}
		n := int64(len(data))
		j.Files = append(j.Files, transfer.File{Path: name, Size: n, Received: n, SHA256: fmt.Sprintf("%x", sha256.Sum256(data))})
		j.Size += n
	}
	j.Received = j.Size
	if err := f.db.Save(&r).Error; err != nil {
		t.Fatal(err)
	}
	return *j
}
