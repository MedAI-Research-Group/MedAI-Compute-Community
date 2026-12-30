package integration

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
)

const transferRoute = "/instance/transfers"

func TestMemberPublicUploadApproval(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	_, member := login(1)
	_, other := login(2)
	for _, kind := range []string{"dataset", "model"} {
		r := transfer.Request{Action: "submit", Source: "local", Kind: kind, Visibility: "public", PublicRequest: true, Name: "New library", Version: "v1", Reason: "sharing", Confirmed: true,
			Files: []transfer.File{{Path: "sample.pt", Size: 3, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("abc")))}}}
		j := f.transferAction(t, member, r)
		if j.State != "pending" || j.ApprovedBy != 0 || !j.PublicRequest {
			t.Fatal("expected public review")
		}
		for _, op := range []string{"start", "approve", "finish"} {
			expectFileResponse(t, f.json("POST", transferRoute, member, transfer.Request{ID: j.ID, Action: op}), 7, nil)
		}
		expectFileResponse(t, f.call("GET", fmt.Sprintf("%s?id=%d", transferRoute, j.ID), other, "", nil, nil), 7, nil)
		f.transferAction(t, member, transfer.Request{ID: j.ID, Action: "withdraw"})
		r.ResourceID = "1"
		expectFileResponse(t, f.json("POST", transferRoute, member, r), 7, nil)
		r.ResourceID = ""
		r.Source = "ssh"
		expectFileResponse(t, f.json("POST", transferRoute, member, r), 7, nil)
	}
}

func TestTransferCenterPublications(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, member := login(1)
	_, other := login(2)
	m := modellibrary.Review{ID: 1, VersionID: 4, OwnerID: owner, Name: "模型甲", Size: 10, Status: "publishing", Source: "private-notes"}
	d := model.DatasetReview{ID: 1, VersionID: 6, OwnerID: owner, Name: "样本乙", Number: 2, Status: "publishing", License: "private-notes"}
	for _, row := range []any{&m, &d, &model.DatasetVersion{ID: 6, OwnerID: owner, Size: 20, Visibility: model.DatasetPrivate},
		&model.DatasetReview{ID: 2, OwnerID: owner, Status: "pending", Name: "private-notes"}} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	type summary struct {
		ID, State, Stage, Message, Result string
		Size, Received                    int64
	}
	read := func(token string) map[string]summary {
		t.Helper()
		var res struct{ Publications []summary }
		response := f.call("GET", transferRoute, token, "", nil, nil)
		expectFileResponse(t, response, 0, &res)
		if strings.Contains(response.Body.String(), "private-notes") {
			t.Fatal("review metadata exposed")
		}
		rows := map[string]summary{}
		for _, p := range res.Publications {
			rows[p.ID] = p
		}
		return rows
	}
	if len(read(other)) != 0 {
		t.Fatal("foreign publication exposed")
	}
	for _, kind := range []string{"model", "dataset"} {
		ctx, finish := filemanager.TrackPublication(t.Context(), kind, 1)
		defer finish()
		filemanager.SetPublicationStage(ctx, "copying")
		var b bytes.Buffer
		if _, err := filemanager.PublicationWriter(ctx, &b).Write([]byte(kind)); err != nil {
			t.Fatal(err)
		}
	}
	for _, token := range []string{member, f.admin} {
		rows := read(token)
		a, b := rows["model-1"], rows["dataset-1"]
		if len(rows) != 2 || a.State != "running" || a.Received != 5 || a.Size != 10 ||
			b.Stage != "copying" || b.Received != 7 || b.Size != 20 {
			t.Fatalf("unexpected publication progress: %+v", rows)
		}
	}
	if err := f.db.Model(&m).Updates(map[string]any{"status": "published", "published_id": 9}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&d).Updates(map[string]any{"status": "failed", "reason": "容量不足"}).Error; err != nil {
		t.Fatal(err)
	}
	rows := read(member)
	if rows["model-1"].Result != "/layout/models?versionId=9" || rows["model-1"].Received != 10 ||
		rows["dataset-1"].State != "failed" || rows["dataset-1"].Message != "容量不足" {
		t.Fatalf("unexpected results: %+v", rows)
	}
}

func workspaceUpload(dir uint, name string, body []byte) transfer.Request {
	return transfer.Request{
		Action: "submit", Kind: "workspace", Source: "local", Name: "test upload",
		DirectoryID: dir, Destination: name,
		Files: []transfer.File{{Path: name, Size: int64(len(body)), SHA256: fmt.Sprintf("%x", sha256.Sum256(body))}},
	}
}

func (f fileFixture) transferAction(t *testing.T, token string, r transfer.Request) transfer.Job {
	t.Helper()
	var j transfer.Job
	expectFileResponse(t, f.json("POST", transferRoute, token, r), 0, &j)
	return j
}

func (f fileFixture) checkWorkspaceTransfer(t *testing.T, token string, dir uint, body []byte) {
	t.Helper()
	j := f.transferAction(t, token, workspaceUpload(dir, "chunked.txt", body))
	if j.State != "waiting" || j.ApprovedBy != 0 || j.Reserved != int64(len(body)) || j.Received != 0 {
		t.Fatal("expected workspace reservation without approval", j)
	}
	expectFileResponse(t, f.json("POST", transferRoute, f.admin, transfer.Request{Action: "approve", ID: j.ID}), 7, nil)
	f.transferAction(t, token, transfer.Request{ID: j.ID, Action: "start"})
	url := fmt.Sprintf("%s?id=%d&file=0&offset=0", transferRoute, j.ID)
	expectFileResponse(t, f.call("PUT", url, token, "application/octet-stream", bytes.NewReader(body), nil), 0, nil)
	done := f.transferAction(t, token, transfer.Request{ID: j.ID, Action: "finish"})
	if done.State != "done" || done.ApprovedBy != 0 || done.Reserved != 0 {
		t.Fatal(done)
	}
	if res := f.call("GET", workDirectoryFile(dir, "raw", j.Destination), token, "", nil, nil); !bytes.Equal(res.Body.Bytes(), body) {
		t.Fatal("workspace contents differ from upload")
	}
}

func TestSSHDatasetVersion(t *testing.T) {
	f := newFileFixture(t)
	owner, _ := f.memberLogin(t)(1)
	const release = "2026年8月25日 · 版本 1.0.1"
	req := transfer.Request{Action: "submit", Kind: "dataset", Source: "ssh", Name: "MIMIC-ECHO", Confirmed: true, Reason: "research"}
	for version, hint := range map[string]string{release: "简介", "1.0.1": "简介", "2": "从 1 开始"} {
		req.Version = version
		if _, err := transfer.Action(t.Context(), owner, false, req); err == nil || !strings.Contains(err.Error(), hint) {
			t.Fatalf("version %q: expected %q, got %v", version, hint, err)
		}
	}
	req.Version, req.Description = "1", release
	j, err := transfer.Action(t.Context(), owner, false, req)
	if err != nil || j.State != "preparing" || j.Version != "1" || j.Description != release {
		t.Fatalf("failed to create first version: %v", err)
	}
	if _, err := transfer.Action(t.Context(), owner, false, req); err == nil || !strings.Contains(err.Error(), "传输任务") {
		t.Fatalf("expected an active transfer conflict, got %v", err)
	}
}

func TestTransferCenter(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, member := login(1)
	foreign, other := login(2)
	if err := f.db.Model(&model.Instance{}).Where("id = ?", f.id).Update("user_id", owner).Error; err != nil {
		t.Fatal(err)
	}
	if err := instance.RegisterWorkDirectories(t.Context()); err != nil {
		t.Fatal(err)
	}
	dir := f.assignedDirectory(t, member, f.id)
	body := []byte("private payload")
	req := workspaceUpload(dir, "private-name", body)
	req.OwnerID = foreign
	req.Files[0].Received = int64(len(body))
	expectFileResponse(t, f.json("POST", transferRoute, other, req), 7, nil)
	expectFileResponse(t, f.json("POST", transferRoute, member, workspaceUpload(dir, "A.py", body)), 7, nil)
	// The unprovisioned workspace cannot reserve space. It must not fall
	// back to an approval request. Libraries still require review.
	expectFileResponse(t, f.json("POST", transferRoute, member, req), 7, nil)
	req.Kind, req.Version = "dataset", "1"
	expectFileResponse(t, f.json("POST", transferRoute, member, req), 7, nil)
	req.Confirmed, req.Reason = true, "private research purpose"
	submitted := f.json("POST", transferRoute, member, req)
	var j transfer.Job
	expectFileResponse(t, submitted, 0, &j)
	if j.ID == 0 || j.OwnerID != owner || j.State != "pending" {
		t.Fatal(j)
	}
	f.checkFileAudit(t, submitted.Header().Get("X-Request-ID"), "transfer.submit", owner, req.Destination, req.Reason)
	detail := fmt.Sprintf("%s?id=%d", transferRoute, j.ID)
	expectFileResponse(t, f.call("GET", detail, other, "", nil, nil), 7, nil)
	var list struct{ Jobs []transfer.Job }
	expectFileResponse(t, f.call("GET", transferRoute, other, "", nil, nil), 0, &list)
	if len(list.Jobs) != 0 {
		t.Fatal("foreign transfer visible")
	}
	review := f.call("GET", detail, f.admin, "", nil, nil)
	type summary struct {
		FileCount                              int
		ManifestRef, SourceRef, DestinationRef string
	}
	var first summary
	expectFileResponse(t, review, 0, &first)
	if first.FileCount != 1 || first.ManifestRef == "" || first.SourceRef == "" || first.DestinationRef == "" {
		t.Fatal("missing review references", first)
	}
	if strings.Contains(review.Body.String(), req.Destination) || strings.Contains(review.Body.String(), req.Files[0].SHA256) {
		t.Fatal("private manifest leaked to reviewer")
	}
	for _, action := range []string{"start", "finish", "retry", "approve", "reject"} {
		expectFileResponse(t, f.json("POST", transferRoute, member, map[string]any{"id": j.ID, "action": action, "admin": true, "authorityId": 888, "reason": "forged"}), 7, nil)
	}
	expectFileResponse(t, f.json("POST", transferRoute, other, transfer.Request{Action: "withdraw", ID: j.ID}), 7, nil)
	denyChunk := func(token string) {
		t.Helper()
		expectFileResponse(t, f.call("PUT", detail+"&file=0&offset=0", token, "application/octet-stream", bytes.NewReader(body), nil), 7, nil)
	}
	denyChunk(member)
	denyChunk(other)
	var pending transfer.Job
	expectFileResponse(t, f.call("GET", detail, member, "", nil, nil), 0, &pending)
	if pending.State != "pending" || pending.ApprovedBy != 0 || pending.Reserved != 0 || pending.Received != 0 || len(pending.Files) != 1 || pending.Files[0].Received != 0 {
		t.Fatal(pending)
	}
	reject := transfer.Request{Action: "reject", ID: j.ID}
	expectFileResponse(t, f.json("POST", transferRoute, f.admin, reject), 7, nil)
	reject.Reason = "missing documentation"
	rejected := f.transferAction(t, f.admin, reject)
	if rejected.State != "rejected" || rejected.Rejection != reject.Reason {
		t.Fatal(rejected)
	}
	denyChunk(member)
	req.PriorID = j.ID
	expectFileResponse(t, f.json("POST", transferRoute, other, req), 7, nil)
	req.Reason = "documentation supplied"
	req.Name = "new-private-target"
	next := f.transferAction(t, member, req)
	if next.ID == 0 || next.ID == j.ID || next.PriorID != j.ID || next.State != "pending" {
		t.Fatal(next)
	}
	var second summary
	expectFileResponse(t, f.call("GET", fmt.Sprintf("%s?id=%d", transferRoute, next.ID), f.admin, "", nil, nil), 0, &second)
	if first.ManifestRef != second.ManifestRef || first.SourceRef != second.SourceRef || first.DestinationRef == second.DestinationRef {
		t.Fatal("resubmission must distinguish a different target for the same file", first, second)
	}
	withdraw := f.json("POST", transferRoute, member, transfer.Request{Action: "withdraw", ID: next.ID})
	var withdrawn transfer.Job
	expectFileResponse(t, withdraw, 0, &withdrawn)
	f.checkFileAudit(t, withdraw.Header().Get("X-Request-ID"), "transfer.withdraw", owner, req.Destination, req.Reason)
	if withdrawn.State != "withdrawn" {
		t.Fatal(withdrawn)
	}
	for _, id := range []uint{j.ID, next.ID} {
		msg := expectFileResponse(t, f.json("POST", transferRoute, f.admin, transfer.Request{Action: "approve", ID: id}), 7, nil)
		if !strings.Contains(msg, "状态") {
			t.Fatal("review should reject a closed application before checking quota", msg)
		}
	}
}
