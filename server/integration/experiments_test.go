package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/google/uuid"
	"github.com/moby/moby/client"
)

func TestExperimentInput(t *testing.T) {
	f := newFileFixture(t)
	owner, token := f.memberLogin(t)(1)
	inst := model.Instance{UserId: ptr(int64(owner)), ContainerStatus: ptr("exited")}
	if err := f.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"op": "submit", "ID": inst.ID, "experiment": "分割", "command": "echo safe", "boot": "old", "key": strings.Repeat("a", 32), "project": "/data", "minutes": 3, "action": "keep", "cards": 1, "notification": "local"}
	for _, p := range []map[string]any{{"epochs": 1.5}, {"password": 123}, {"learningRate": -1}, {"seed": -1}, {"batchSize": 0}} {
		body["parameters"] = p
		res := f.json("POST", "/instance/training", token, body)
		expectFileResponse(t, res, 7, nil)
		if !strings.Contains(res.Body.String(), "超参数") {
			t.Fatal(res.Body.String())
		}
	}
	body["parameters"] = map[string]any{"epochs": 1, "learningRate": 0.001, "seed": 0, "batchSize": 2}
	res := f.json("POST", "/instance/training", token, body)
	expectFileResponse(t, res, 7, nil)
	if !strings.Contains(res.Body.String(), "启动") {
		t.Fatal(res.Body.String())
	}
	for _, field := range []string{"direction", "workspaceId", "commit", "image", "datasets"} {
		body[field] = "forged"
		res = f.json("POST", "/instance/training", token, body)
		expectFileResponse(t, res, 7, nil)
		if !strings.Contains(res.Body.String(), "请求无效") {
			t.Fatal(res.Body.String())
		}
		delete(body, field)
	}
}

func TestExperimentLaunchSnapshot(t *testing.T) {
	f := newFileFixture(t)
	owner, _ := f.memberLogin(t)(1)
	var user system.SysUser
	if err := f.db.First(&user, owner).Error; err != nil {
		t.Fatal(err)
	}
	binding := model.ResearchBinding{OwnerUUID: user.UUID.String(), WorkspaceID: "w1", DirectionID: "d1", Direction: "影像"}
	if err := f.db.Save(&binding).Error; err != nil {
		t.Fatal(err)
	}
	r := model.TrainingRun{OwnerID: owner, OwnerUUID: user.UUID.String(), OwnerSubject: *user.ExternalSub, SessionVersion: user.SessionVersion, Project: "/data", Run: uuid.NewString()}
	inst := model.Instance{UserId: ptr(int64(owner)), ProvisionedSpec: &model.ResourceSpec{CpuCores: 4, MemoryGb: 16}, GPUDeviceIDs: []string{"GPU-01234567-1234-1234-1234-123456789abc"}, DatasetMounts: []model.DatasetMount{
		{Reference: "set-one", Visibility: model.DatasetPublic, Source: "/host/private", Target: "/a"},
		{Reference: "private:@v/123", Visibility: model.DatasetPrivate, Source: "/host/member", Target: "/datasets/private/21/v3", Version: "v3"},
	}}
	service.CaptureTrainingMetadata(context.Background(), f.db, &r, inst, nil, "")
	if r.Metadata.DirectionID != "fresh" || r.Metadata.Direction != "文本" || r.Metadata.WorkspaceID != "1" || len(r.Metadata.Datasets) != 2 || r.Metadata.Datasets[1].Visibility != model.DatasetPrivate || r.Metadata.Commit != "" || r.Metadata.Dirty != nil {
		t.Fatalf("unexpected snapshot: %+v", r.Metadata)
	}
	raw, _ := json.Marshal(r)
	if r.Metadata.Datasets[0].Version != "" || r.Metadata.Datasets[1].Version != "v3" || r.Metadata.Datasets[1].Reference != "private:@v/123" {
		t.Fatalf("lost version or inferred a legacy version: %+v", r.Metadata.Datasets)
	}
	if strings.Contains(string(raw), "/host/") || r.Cards != 1 || r.Metadata.CPU != 4 || r.Metadata.Memory != 16 {
		t.Fatal("wrong resource snapshot or host path disclosed")
	}
	for _, tc := range []struct {
		output, commit string
		dirty          *bool
	}{
		{strings.Repeat("a", 40) + " 0", strings.Repeat("a", 40), ptr(false)},
		{strings.Repeat("b", 40) + " 1", strings.Repeat("b", 40), ptr(true)},
		{"no git", "", nil},
		{strings.Repeat("a", 40) + " 1\nsecret", "", nil},
	} {
		t.Run(tc.output[:5], func(t *testing.T) {
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch {
				case strings.HasSuffix(req.URL.Path, "/containers/train/exec"):
					var opts struct{ User, WorkingDir string }
					if json.NewDecoder(req.Body).Decode(&opts) != nil || opts.User != "123:123" || opts.WorkingDir != "/data" {
						t.Error("unexpected probe identity or root")
					}
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"Id":"probe"}`)
				case strings.HasSuffix(req.URL.Path, "/exec/probe/start"):
					if _, err := io.Copy(io.Discard, req.Body); err != nil {
						t.Error(err)
						return
					}
					conn, rw, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					defer conn.Close()
					fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n%s\r\n", tc.output)
					rw.Flush()
				default:
					t.Errorf("unexpected operation %s", req.URL.Path)
					http.NotFound(w, req)
				}
			}))
			defer daemon.Close()
			cli, err := engine.New(client.WithHost(strings.Replace(daemon.URL, "http://", "tcp://", 1)), client.WithAPIVersion("1.45"))
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			next := model.TrainingRun{OwnerID: owner, OwnerUUID: r.OwnerUUID, OwnerSubject: r.OwnerSubject, SessionVersion: r.SessionVersion, Project: "/data", Container: "train"}
			service.CaptureTrainingMetadata(context.Background(), f.db, &next, inst, cli, "123:123")
			m := next.Metadata
			if m.Commit != tc.commit || (m.Dirty == nil) != (tc.dirty == nil) || tc.dirty != nil && *m.Dirty != *tc.dirty {
				t.Fatalf("unexpected git evidence: %+v", m)
			}
		})
	}
}

func TestExperimentArchive(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, token := login(1)
	_, other := login(2)
	var account system.SysUser
	if err := f.db.First(&account, owner).Error; err != nil {
		t.Fatal(err)
	}
	// The instance no longer exists. A retried submission and a manual run
	// must retain separate snapshots and share their experiment.
	for i, sha := range []string{"a", "b", "c"} {
		r := model.TrainingRun{Run: uuid.NewString(), OwnerID: owner, OwnerUUID: account.UUID.String(), Experiment: "分割", InstanceID: 77, ExecID: "private-exec", Status: "failed", Metadata: model.RunMetadata{Commit: strings.Repeat(sha, 40)}}
		if i == 1 {
			r.Submission = ptr("private-submission")
			r.OwnerSubject = *account.ExternalSub
			r.OwnerUUID = uuid.NewString() // a previous session grant of the same subject
		}
		if i == 2 {
			r.OwnerUUID = uuid.NewString()
		}
		if err := f.db.Create(&r).Error; err != nil {
			t.Fatal(err)
		}
	}
	type summary struct {
		Run, ExperimentID, Source string
		AccountID                 uint
		Metadata                  model.RunMetadata
	}
	archive := func(user string) []summary {
		var rows []summary
		res := f.call("GET", "/instance/training?archive=1", user, "", nil, nil)
		expectFileResponse(t, res, 0, &rows)
		if strings.Contains(res.Body.String(), "private-") {
			t.Fatal("internal execution data exposed")
		}
		return rows
	}
	if rows := archive(other); len(rows) != 0 {
		t.Fatal("another member could read the archive")
	}
	rows := archive(token)
	if len(rows) != 2 || rows[0].Run == rows[1].Run || rows[0].ExperimentID == "" || rows[0].ExperimentID != rows[1].ExperimentID || rows[0].AccountID != owner || rows[0].Source != "submit" || rows[1].Source != "manual" || rows[0].Metadata.Commit != strings.Repeat("b", 40) || rows[1].Metadata.Commit != strings.Repeat("a", 40) {
		t.Fatalf("archive: %+v", rows)
	}
}
