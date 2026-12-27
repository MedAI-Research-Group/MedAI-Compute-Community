package integration

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// The engine and workspace outlive each worker. Only the launcher fixture
// simulates the durable pre-start claim, bypassing hardware and quota preflight.
// Each recovery runs the production reconciler in a fresh address space.
func TestTrainingProcessRestart(t *testing.T) {
	if phase := os.Getenv("MEDAI_TEST_TRAINING_WORKER"); phase != "" {
		trainingRestartWorker(t, phase)
		return
	}
	for _, tc := range []struct {
		status  string
		running bool
		exit    string
		reason  string
	}{
		{"running", true, "null", "running"},
		{"success", false, "42", "success"},
		{"unknown", false, "null", "exit"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			f := newFileFixture(t)
			owner, token := f.memberLogin(t)(1)
			var user system.SysUser
			must(f.db.First(&user, owner).Error)
			var database string
			must(f.db.Raw("SELECT file FROM pragma_database_list WHERE name = 'main'").Row().Scan(&database))
			binary, err := os.Executable()
			must(err)
			worker := func(phase string) {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, binary, "-test.run=^TestTrainingProcessRestart$", "-test.count=1")
				cmd.Dir = filepath.Dir(database)
				cmd.Env = append(os.Environ(), "MEDAI_TEST_TRAINING_WORKER="+phase)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s worker: %v\n%s", phase, err, out)
				}
			}

			const card = "GPU-aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
			path := filepath.Join(filepath.Dir(f.dir), "medai-tianqi-restart")
			must(os.Mkdir(path, 0700))
			batch := uuid.NewString()
			var starts, inspections atomic.Int32
			engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/_ping"):
					w.Header().Set("API-Version", "1.45")
				case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/exec/only/start"):
					if starts.Add(1) != 1 {
						t.Error("replayed launch")
					}
					for name, data := range map[string]string{"medai-" + batch + ".log": "epoch 1", "best.ckpt": "synthetic checkpoint"} {
						if err := os.WriteFile(filepath.Join(path, name), []byte(data), 0600); err != nil {
							t.Error(err)
						}
					}
					panic(http.ErrAbortHandler) // accepted, but the caller never gets the reply
				case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/containers/train/json"):
					fmt.Fprintf(w, `{"Id":"train","State":{"Running":true,"Status":"running","Pid":42,"StartedAt":"boot"},"HostConfig":{"DeviceRequests":[{"Driver":"nvidia","DeviceIDs":[%q]}]}}`, card)
				case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/exec/only/json") && starts.Load() == 1:
					inspections.Add(1)
					fmt.Fprintf(w, `{"ID":"only","ContainerID":"train","Running":%t,"ExitCode":%s}`, tc.running, tc.exit)
				default:
					t.Errorf("unexpected engine operation %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer engine.Close()
			node := computenode.ComputeNode{UseTls: ptr(false), DockerAddress: ptr(strings.Replace(engine.URL, "http://", "tcp://", 1))}
			must(f.db.Create(&node).Error)
			dir := model.WorkDirectory{Name: filepath.Base(path), Path: path, OwnerID: &owner, NodeID: node.ID}
			must(f.db.Create(&dir).Error)
			inst := model.Instance{
				UserId: ptr(int64(owner)), NodeId: ptr(int64(node.ID)), WorkDirectoryID: &dir.ID,
				ContainerId: ptr("train"), ContainerStatus: ptr("running"), GPUDeviceIDs: []string{card},
			}
			must(f.db.Create(&inst).Error)
			run := model.TrainingRun{
				Run: batch, OwnerID: owner, OwnerUUID: user.UUID.String(), SessionVersion: user.SessionVersion,
				InstanceID: inst.ID, NodeID: node.ID, DirectoryID: dir.ID, Container: "train", Boot: "boot",
				Submission: ptr(strings.Repeat("a", 64)), Cards: 1, LaunchDevices: []string{card},
				Status: "starting", Action: "stop", SubmittedAction: "stop", Notification: "local",
			}
			must(f.db.Create(&run).Error)
			worker("launch")
			var claim model.TrainingRun
			must(f.db.First(&claim, run.ID).Error)
			if starts.Load() != 1 || claim.Status != "unknown" || claim.StartedAt != nil || claim.LaunchAttempt == nil {
				t.Fatalf("missing unacknowledged launch: %+v", claim)
			}
			url := fmt.Sprintf("/instance/training?ID=%d", inst.ID)
			var finished time.Time
			for pass := 1; pass <= 2; pass++ {
				worker("recover")
				var rows []service.TrainingRecord
				expectFileResponse(t, f.call("GET", url, token, "", nil, nil), 0, &rows)
				if len(rows) != 1 || rows[0].Run != batch || rows[0].Status != tc.status || rows[0].Action != "keep" {
					t.Fatalf("restart %d: %+v", pass, rows)
				}
				row := rows[0]
				if tc.status == "unknown" {
					if row.StartedAt != nil || !strings.Contains(row.Result, "待核对") {
						t.Fatalf("unverified receipt: %+v", row)
					}
				} else if row.StartedAt == nil || !row.StartedAt.Equal(*claim.LaunchAttempt) {
					t.Fatalf("changed start: %+v", row)
				}
				var inbox struct{ Rows []model.Notice }
				expectFileResponse(t, f.call("GET", "/instance/notices", token, "", nil, nil), 0, &inbox)
				action := "training.reconcile"
				wantReads := int32(pass)
				if tc.status == "success" {
					action = "training.keep"
					wantReads = 1
					if row.FinishedAt == nil || row.ActionOutcome != "retained" || row.Delivery != "local" || len(inbox.Rows) != 1 || inbox.Rows[0].TrainingID != run.ID || !strings.Contains(inbox.Rows[0].Message, "成功") {
						t.Fatalf("completion: %+v %+v", row, inbox)
					}
					if pass == 2 && !row.FinishedAt.Equal(finished) {
						t.Fatal("completion clock moved")
					}
					finished = *row.FinishedAt
				} else if row.FinishedAt != nil || row.ActionOutcome != "" || len(inbox.Rows) != 0 {
					t.Fatalf("premature completion: %+v %+v", row, inbox)
				}
				if starts.Load() != 1 || inspections.Load() != wantReads {
					t.Fatalf("starts=%d inspections=%d", starts.Load(), inspections.Load())
				}
				var audit struct{ List []system.ComputeEvent }
				expectFileResponse(t, f.call("GET", fmt.Sprintf("/hostSystem/audit?instanceId=%d&action=%s", inst.ID, action), f.admin, "", nil, nil), 0, &audit)
				if len(audit.List) != 1 || audit.List[0].Reason != tc.reason {
					t.Fatalf("unexpected audit: %+v", audit)
				}
			}
			current, err := new(service.InstanceService).GetInstance(t.Context(), fmt.Sprint(inst.ID))
			must(err)
			if current.ContainerStatus == nil || *current.ContainerStatus != "running" || !slices.Equal(current.GPUDeviceIDs, []string{card}) {
				t.Fatal("released or changed assignment")
			}
			var log string
			expectFileResponse(t, f.call("GET", url+"&run="+batch, token, "", nil, nil), 0, &log)
			checkpoint, err := os.ReadFile(filepath.Join(path, "best.ckpt"))
			must(err)
			if log != "epoch 1" || string(checkpoint) != "synthetic checkpoint" {
				t.Fatal("lost training artifacts")
			}
		})
	}
}

func trainingRestartWorker(t *testing.T, phase string) {
	db, err := gorm.Open(sqlite.Open("file:compute.db?mode=rw"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	global.GVA_DB = db
	global.GVA_LOG = zap.NewNop()
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	var runs []model.TrainingRun
	if err := db.Find(&runs).Error; err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("expected one synthetic run, got %d", len(runs))
	}
	run := runs[0]
	var node computenode.ComputeNode
	if err := db.First(&node, run.NodeID).Error; err != nil {
		t.Fatal(err)
	}
	if node.DockerAddress == nil || !strings.HasPrefix(*node.DockerAddress, "tcp://127.0.0.1:") {
		t.Fatal("expected loopback fixture")
	}
	if phase == "recover" {
		if err := service.ReconcileTraining(t.Context()); err != nil {
			t.Fatal(err)
		}
		return
	}
	if phase != "launch" || run.Status != "starting" {
		t.Fatal("unexpected launch state")
	}
	cli, err := new(service.DockerService).CreateDockerClient(&node)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	now := time.Now().UTC()
	run.ExecID, run.LaunchAttempt, run.Status, run.Action = "only", &now, "unknown", "keep"
	if err := db.Save(&run).Error; err != nil {
		t.Fatal(err)
	}
	if err := cli.ContainerExecStart(t.Context(), run.ExecID, container.ExecStartOptions{Detach: true}); err == nil {
		t.Fatal("unexpected start acknowledgement")
	}
}
