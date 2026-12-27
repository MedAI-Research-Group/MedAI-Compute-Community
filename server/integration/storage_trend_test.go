package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	svc "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

func TestStorageTrend(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, _ := login(1)
	teacher, viewer := login(2)
	other, _ := login(3)
	root := t.TempDir()
	t.Setenv("EVAL_DATASETS_ROOT", root)
	t.Setenv("MEDAI_PROJECT_QUOTA", "")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	day := time.Date(2025, 1, 1, 16, 10, 0, 0, time.UTC)
	dir := filepath.Join(filepath.Dir(f.dir), "medai-tianqi-idle")
	must(os.Mkdir(dir, 0700))
	must(f.db.Create(&model.WorkDirectory{OwnerID: &owner, Path: dir, Name: filepath.Base(dir), IdleSince: &day}).Error)
	must(svc.SetStorageLimit(t.Context(), "workspace", owner, ptr(int64(9))))
	public := filepath.Join(root, collectionDirectory, "public")
	must(os.MkdirAll(public, 0700))
	must(os.WriteFile(filepath.Join(public, "common"), make([]byte, 65536), 0600))
	hidden := filepath.Join(root, collectionDirectory, "private", fmt.Sprint(other))
	must(os.MkdirAll(hidden, 0700))
	must(os.WriteFile(filepath.Join(hidden, "hidden"), make([]byte, 65536), 0600))
	sample := func(offset int) { must(svc.CollectStorageSnapshot(t.Context(), day.AddDate(0, 0, offset))) }
	sample(0)
	file := filepath.Join(dir, "model")
	must(os.WriteFile(file, make([]byte, 131072), 0600))
	sample(0)
	sample(1)
	must(os.Remove(file))
	sample(2)
	sample(4)
	must(os.Remove(dir))
	sample(5)
	const path = "/instance/gpuUsage"
	grant := func(enabled bool) {
		expectFileResponse(t, f.json("POST", path, f.admin, map[string]any{"viewerId": teacher, "ownerId": owner, "grant": enabled}), 0, nil)
	}
	grant(true)
	const query = path + "?workspaceId=1&period=custom&from=2025-01-01&to=2025-01-07"
	selected := query + fmt.Sprintf("&ownerId=%d", owner)
	type reading struct {
		UsedBytes, IdleBytes, LimitGiB, DeltaBytes *int64
		Status                                     string
	}
	type result struct {
		Storage struct {
			Earliest map[string]string
			Days     []struct{ Workspace, Private, Public reading }
		}
	}
	read := func(url string) result {
		var r result
		expectFileResponse(t, f.call("GET", url, viewer, "", nil, nil), 0, &r)
		return r
	}
	r := read(selected)
	days := r.Storage.Days
	if len(days) != 7 || r.Storage.Earliest["workspace"] != "2025-01-02" || days[0].Workspace.Status != "history" || days[4].Workspace.Status != "missing" || days[5].Workspace.DeltaBytes != nil {
		t.Fatalf("gaps: %+v", r)
	}
	if failed := days[6].Workspace; failed.Status != "missing" || failed.UsedBytes != nil || failed.DeltaBytes != nil {
		t.Fatalf("unreadable retained directory: %+v", failed)
	}
	w := days[2].Workspace
	if w.DeltaBytes == nil || *w.DeltaBytes <= 0 || w.IdleBytes == nil || w.UsedBytes == nil || *w.IdleBytes != *w.UsedBytes ||
		w.LimitGiB == nil || *w.LimitGiB != 9 || days[3].Workspace.DeltaBytes == nil || *days[3].Workspace.DeltaBytes >= 0 {
		t.Fatalf("retained directory: %+v", r)
	}
	all := read(query).Storage.Days[2]
	if all.Private.UsedBytes == nil || *all.Private.UsedBytes != 0 || all.Public.UsedBytes == nil || *all.Public.UsedBytes == 0 ||
		days[2].Public.UsedBytes == nil || *all.Public.UsedBytes != *days[2].Public.UsedBytes {
		t.Fatal("scope or public total incorrect")
	}
	must(f.db.Model(&model.StorageSnapshot{}).Where("owner_id = ? AND kind = ? AND day = ?", owner, "workspace", "2025-01-02").Update("workspace_id", "2").Error)
	scoped := read(selected).Storage
	if scoped.Earliest["workspace"] != "2025-01-03" || scoped.Days[1].Workspace.UsedBytes != nil || scoped.Days[2].Workspace.DeltaBytes != nil {
		t.Fatal("old workspace leaked", scoped)
	}
	grant(false)
	expectFileResponse(t, f.call("GET", selected, viewer, "", nil, nil), 7, nil)
	expectFileResponse(t, f.call("GET", query, viewer, "", nil, nil), 7, nil)
}
