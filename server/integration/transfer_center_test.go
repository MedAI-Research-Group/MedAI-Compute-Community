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
		DirectoryID: dir, Destination: name, Confirmed: true, Reason: "private research purpose",
		Files: []transfer.File{{Path: name, Size: int64(len(body)), SHA256: fmt.Sprintf("%x", sha256.Sum256(body))}},
	}
}

func (f fileFixture) transferAction(t *testing.T, token string, r transfer.Request) transfer.Job {
	t.Helper()
	var j transfer.Job
	expectFileResponse(t, f.json("POST", transferRoute, token, r), 0, &j)
	return j
}

func (f fileFixture) approveUpload(t *testing.T, token string, dir uint, name string, body []byte) uint {
	t.Helper()
	j := f.transferAction(t, token, workspaceUpload(dir, name, body))
	approve := transfer.Request{Action: "approve", ID: j.ID}
	approved := f.transferAction(t, f.admin, approve)
	if approved.State != "waiting" || approved.ApprovedBy == 0 || approved.Reserved != int64(len(body)) || approved.Received != 0 {
		t.Fatal("invalid approval", approved)
	}
	expectFileResponse(t, f.json("POST", transferRoute, f.admin, approve), 7, nil)
	return j.ID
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
	req.Destination = "new-private-target"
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
