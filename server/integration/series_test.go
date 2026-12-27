package integration

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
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
	run := model.TrainingRun{Run: uuid.NewString(), OwnerID: owner, OwnerSubject: "medai-pulse:user:1", NodeID: 1, DirectoryID: dir.ID, InstanceID: 9, Boot: "boot", StartedAt: &start, FinishedAt: &end, LaunchDevices: []string{"one", "two"}}
	must(f.db.Create(&run).Error)
	for i, d := range run.LaunchDevices {
		a := model.GPUAllocation{OwnerID: owner, NodeID: 1, InstanceID: 9, StartedAt: start, Device: d}
		must(f.db.Create(&a).Error)
		for j, boot := range []string{"boot", "other", "boot"} {
			at := start.Add(time.Duration(j*31) * time.Second)
			must(f.db.Create(&model.GPUReading{AllocationID: a.ID, At: at, Run: boot, Memory: ptr(float64(20 + i))}).Error)
		}
	}
	url := "/instance/training?series=" + run.Run
	expectFileResponse(t, f.json("GET", url, other, nil), 7, nil)
	read := func(cursor string) service.SeriesPage {
		var page service.SeriesPage
		expectFileResponse(t, f.json("GET", url+"&cursor="+cursor, token, nil), 0, &page)
		return page
	}
	empty := read("")
	if len(empty.Points) != 0 || len(empty.Warnings) == 0 || len(empty.GPU) != 2 || len(empty.GPU[0]) != 1 || len(empty.GPU[1]) != 1 || *empty.GPU[1][0].Value != 21 {
		t.Fatal(empty)
	}
	root := filepath.Join(f.dir, "medai-"+run.Run+".events")
	must(os.Mkdir(root, 0700))
	file := filepath.Join(root, "events.out.tfevents.synthetic")
	b, err := hex.DecodeString("1a00000000000000129bd82d0900000040fc54d94110072a0d0a0b0a046c6f7373150000803edc831689")
	must(err)
	must(os.WriteFile(file, b, 0600))
	page := read("")
	if len(page.Points) != 1 || page.Points[0].Value != .25 || page.Cursor == "" {
		t.Fatal(page)
	}
	expectFileResponse(t, f.json("GET", url+"&cursor="+page.Cursor, other, nil), 7, nil)
	if delta := read(page.Cursor); len(delta.Points) != 0 || delta.Reset {
		t.Fatal(delta)
	}
	must(os.WriteFile(file, append(b, b...), 0600))
	bestURL := "/instance/training?best=" + run.Run
	rule := map[string]string{"source": "net", "metric": "loss", "split": "train", "direction": "min"}
	expectFileResponse(t, f.json("GET", bestURL, other, nil), 7, nil)
	expectFileResponse(t, f.json("POST", bestURL, other, rule), 7, nil)
	var result service.BestResult
	expectFileResponse(t, f.json("POST", bestURL, token, rule), 0, &result)
	if result.Best != nil || result.Warning == "" || result.Candidate == nil || result.Candidate.Step != 7 || result.Candidate.Value != .25 || !result.Duplicates {
		t.Fatal(result)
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
	var restored service.BestResult
	expectFileResponse(t, f.json("GET", bestURL, token, nil), 0, &restored)
	if !restored.Verified || restored.Best == nil || restored.Best.Step != 7 {
		t.Fatal(restored)
	}
	if restored.DirectoryID != dir.ID || restored.Run != run.Run || restored.IndexHash == "" || restored.Best.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("missing retained model selection: %+v", restored)
	}
	const transfers = "/instance/transfers"
	importModel := transfer.Request{
		Action: "inspect", Source: "workspace", SourceID: restored.DirectoryID,
		Run: restored.Run, Digest: restored.Best.SHA256, IndexHash: restored.IndexHash,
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
	importModel.Name, importModel.Version = restored.Best.Source, "step-7"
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
	must(f.db.Model(&run).Updates(map[string]any{"experiment": "=1+1", "project": "/data/private", "result": "token=private", "status": "success", "command_digest": "private"}).Error)
	selection := []string{run.Run}
	export := func(format string) []byte {
		t.Helper()
		data, err := service.TrainingExport(t.Context(), owner, selection, format)
		must(err)
		if bytes.Contains(data, []byte("private")) || bytes.Contains(data, []byte(run.OwnerSubject)) {
			t.Fatal("sensitive fields in export")
		}
		return data
	}
	rows, err := csv.NewReader(bytes.NewReader(export("csv"))).ReadAll()
	must(err)
	if len(rows) != 4 || rows[1][1] != "'=1+1" || rows[1][3] != "loss" || rows[1][6] != "7" || rows[1][9] != "0.25" || rows[3][7] != "2" || rows[3][9] != "21" {
		t.Fatal(rows)
	}
	checkIndex := func(available bool) {
		t.Helper()
		var records []struct {
			Model  service.BestResult
			Status string
		}
		must(json.Unmarshal(export("json"), &records))
		if len(records) != 1 || records[0].Status != "success" || records[0].Model.Verified != available || records[0].Model.Best == nil || records[0].Model.Best.SHA256 != restored.Best.SHA256 {
			t.Fatal(records)
		}
	}
	checkIndex(true)
	if _, err := service.TrainingExport(t.Context(), owner, []string{run.Run, uuid.NewString()}, "json"); err == nil {
		t.Fatal("partial selection exported")
	}
	t.Setenv("MEDAI_PROJECT_QUOTA", "0")
	for _, session := range []string{other, token} {
		expectFileResponse(t, f.json("POST", "/instance/training?export=csv", session, selection), 7, nil)
	}
	download := "/instance/training?artifact=" + run.Run + "&sha256=" + restored.Best.SHA256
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
	checkIndex(false)
	var removed service.BestResult
	expectFileResponse(t, f.json("GET", bestURL, token, nil), 0, &removed)
	if removed.Verified || removed.Best == nil || removed.Warning == "" {
		t.Fatal(removed)
	}
	if delta := read(page.Cursor); len(delta.Points) != 1 || delta.Reset {
		t.Fatal(delta)
	}
	must(os.WriteFile(copyPath, data, 0600))
	must(f.db.Model(&system.SysUser{}).Where("id = ?", owner).Update("enable", 2).Error)
	if file, _, err := service.TrainingArtifact(t.Context(), owner, run.Run, restored.Best.SHA256); err == nil {
		file.Close()
		t.Fatal("disabled member downloaded model")
	}
	if _, err := service.TrainingExport(t.Context(), owner, selection, "json"); err == nil {
		t.Fatal("disabled member exported archive")
	}
	must(f.db.Model(&system.SysUser{}).Where("id = ?", owner).Update("enable", 1).Error)
	readModel()
	must(f.db.Model(&dir).Update("owner_id", nil).Error)
	denyImport(token, importModel)
	expectFileResponse(t, f.json("GET", download, token, nil), 7, nil)
	if _, err := service.TrainingExport(t.Context(), owner, selection, "csv"); err == nil {
		t.Fatal("export after directory revocation")
	}
	expectFileResponse(t, f.json("GET", bestURL, token, nil), 7, nil)
	if revoked := read(page.Cursor); !revoked.Reset || len(revoked.Points) != 0 {
		t.Fatal(revoked)
	}
}
