package integration

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/checkpoint"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"github.com/google/uuid"
)

func TestExperimentSeries(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, token := login(1)
	_, other := login(2)
	start := time.Unix(1699999990, 0).UTC()
	end := start.Add(time.Minute)
	dir := model.WorkDirectory{Name: filepath.Base(f.dir), Path: f.dir, NodeID: 1, OwnerID: &owner}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.db.Create(&dir).Error)
	original := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(1)), WorkDirectoryID: &dir.ID}
	original.ID = 9
	must(f.db.Create(&original).Error)
	run := model.TrainingRun{Run: uuid.NewString(), OwnerID: owner, OwnerSubject: "medai-pulse:user:1", NodeID: 1, DirectoryID: dir.ID, InstanceID: 9, Boot: "boot", Status: "success", Notified: true, StartedAt: &start, FinishedAt: &end, LaunchDevices: []string{"one", "two"}}
	must(f.db.Create(&run).Error)
	for _, query := range []string{"series=" + run.Run, "best=" + run.Run} {
		expectFileResponse(t, f.json("GET", "/instance/training?"+query, token, nil), 7, nil)
	}
	expectFileResponse(t, f.json("POST", "/instance/training?export=csv", token, []string{run.Run}), 7, nil)
	expectFileResponse(t, f.json("POST", "/instance/training", token, map[string]any{"ID": original.ID, "op": "register"}), 7, nil)
	// Pending legacy registrations must never launch on upgrade.
	pending := model.TrainingRun{Run: uuid.NewString(), OwnerID: owner, InstanceID: original.ID,
		DirectoryID: dir.ID, NodeID: 1, Status: "waiting", Action: "keep"}
	must(f.db.Create(&pending).Error)
	must(service.ReconcileTraining(t.Context()))
	must(f.db.First(&pending, pending.ID).Error)
	if pending.Status != "cancelled" || pending.FinishedAt == nil || pending.ExecID != "" || pending.StartedAt != nil {
		t.Fatal("legacy registration was not retired safely")
	}
	// Restore a known index and copy in the retained directory. Reads must
	// remain available with quota writes disabled and source files absent.
	header := fmt.Sprintf(`{"__metadata__":{"run":"%s","step":"7","version":"1"},"w":{"dtype":"U8","shape":[1],"data_offsets":[0,1]}}`, run.Run)
	data := append(append(binary.LittleEndian.AppendUint64(nil, uint64(len(header))), header...), 42)
	copyPath := filepath.Join(f.dir, "saved.safetensors")
	must(os.WriteFile(copyPath, data, 0600))
	index := fmt.Sprintf(`{"run":"%s","step":7,"value":0.25,"metric":"loss","split":"train","direction":"min","source":"net","path":"saved.safetensors","size":%d,"sha256":"%x"}`, run.Run, len(data), sha256.Sum256(data))
	updateIndex := func(value string) {
		t.Helper()
		must(f.db.Table("training_runs").Where("id = ?", run.ID).UpdateColumn("best_index", value).Error)
	}
	updateIndex(index)
	must(new(service.InstanceService).DeleteInstance(t.Context(), "9", owner, false))
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	stored, hash, err := service.TransferArtifactIndex(t.Context(), owner, dir.ID, run.Run, digest)
	must(err)
	if stored.Step != 7 || stored.SHA256 != digest || hash != fmt.Sprintf("%x", sha256.Sum256([]byte(index))) {
		t.Fatal("retained checkpoint metadata changed")
	}
	const transfers = "/instance/transfers"
	importModel := transfer.Request{
		Action: "inspect", Source: "workspace", SourceID: dir.ID,
		Run: run.Run, Digest: digest, IndexHash: hash,
	}
	var preview struct {
		Files    []transfer.File
		Folder   bool
		Training checkpoint.Index
	}
	expectFileResponse(t, f.json("POST", transfers, token, importModel), 0, &preview)
	if preview.Folder || len(preview.Files) != 1 || preview.Files[0].Path != filepath.Base(copyPath) ||
		preview.Files[0].Size != int64(len(data)) || preview.Files[0].SHA256 != importModel.Digest ||
		preview.Training.Run != run.Run || preview.Training.Metric != "loss" || preview.Training.Step != 7 {
		t.Fatalf("unexpected model preview: %+v", preview)
	}
	importModel.Kind, importModel.Visibility, importModel.Files = "model", "private", preview.Files
	importModel.Name, importModel.Version = stored.Source, "step-7"
	importModel.Reason, importModel.Confirmed = "reuse trained weights", true
	denyImport := func(session string, request transfer.Request) {
		t.Helper()
		for _, action := range []string{"inspect", "submit"} {
			request.Action = action
			expectFileResponse(t, f.json("POST", transfers, session, request), 7, nil)
		}
	}
	denyImport(other, importModel)
	missingIndex := importModel
	missingIndex.IndexHash = ""
	denyImport(token, missingIndex)
	wrongDigest := importModel
	wrongDigest.Digest = strings.Repeat("0", 64)
	denyImport(token, wrongDigest)
	// A new selection can refer to identical bytes. The preview must still expire.
	updateIndex(strings.Replace(index, "0.25", "0.2", 1))
	denyImport(token, importModel)
	updateIndex(index)
	importModel.Action = "submit"
	var job transfer.Job
	expectFileResponse(t, f.json("POST", transfers, token, importModel), 0, &job)
	if job.ID == 0 || job.OwnerID != owner || job.State != "pending" || job.Run != run.Run ||
		job.SourceID != dir.ID || job.Digest != importModel.Digest || job.IndexHash != importModel.IndexHash || job.Size != int64(len(data)) {
		t.Fatalf("unexpected model application: %+v", job)
	}
	// Withdraw the pending request so its name reservation cannot mask a
	// stale file or permission failure on subsequent submissions.
	expectFileResponse(t, f.json("POST", transfers, token, transfer.Request{Action: "withdraw", ID: job.ID}), 0, nil)
	download := "/instance/training?artifact=" + run.Run + "&sha256=" + digest
	readModel := func() {
		t.Helper()
		res := f.json("GET", download, token, nil)
		if res.Header().Get("Cache-Control") != "no-store" || res.Header().Get("Content-Type") != "application/octet-stream" || !bytes.Equal(res.Body.Bytes(), data) {
			t.Fatal(res.Body.String())
		}
	}
	readModel()
	expectFileResponse(t, f.json("GET", download, other, nil), 7, nil)
	expectFileResponse(t, f.json("GET", download+"0", token, nil), 7, nil)
	must(f.db.Model(&dir).Update("idle_since", nil).Error)
	reused := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(1)), WorkDirectoryID: &dir.ID}
	must(f.db.Create(&reused).Error)
	readModel()
	must(os.WriteFile(copyPath, append(bytes.Clone(data[:len(data)-1]), 43), 0600))
	denyImport(token, importModel)
	expectFileResponse(t, f.json("GET", download, token, nil), 7, nil)
	must(os.Remove(copyPath))
	denyImport(token, importModel)
	expectFileResponse(t, f.json("GET", download, token, nil), 7, nil)
	must(os.WriteFile(copyPath, data, 0600))
	must(f.db.Model(&system.SysUser{}).Where("id = ?", owner).Update("enable", 2).Error)
	if file, _, err := service.TrainingArtifact(t.Context(), owner, run.Run, digest); err == nil {
		file.Close()
		t.Fatal("disabled member downloaded model")
	}
	must(f.db.Model(&system.SysUser{}).Where("id = ?", owner).Update("enable", 1).Error)
	readModel()
	must(f.db.Model(&dir).Update("owner_id", nil).Error)
	denyImport(token, importModel)
	expectFileResponse(t, f.json("GET", download, token, nil), 7, nil)
}
