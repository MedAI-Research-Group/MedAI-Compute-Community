package integration

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/google/uuid"
)

type trainingBaseline struct {
	Run, Model     string
	Files, Records map[string]string
	Size           int64
}

func (m recoveryManifest) sealArchives(t *testing.T) {
	sums := runRehearsalCommand(t, "backup", "sha256sum", "manifest.json", "db.tar", "files.tar")
	recoveryOK(t, os.WriteFile("backup/SHA256SUMS", []byte(sums), 0600))
	t.Logf("C5 synthetic v1 %s", sums)
}
func (m recoveryManifest) checkArchives(t *testing.T) {
	runRehearsalCommand(t, "backup", "sha256sum", "-c", "SHA256SUMS")
}

// Include non-API fields (owner subjects, workspace IDs and active keys).
func ledgerBaseline(t *testing.T, f fileFixture) map[string]string {
	sums := map[string]string{}
	for _, name := range []string{"GPUGrant", "GPUGrantEvent", "GPURequest", "ShutdownPlan", "TrainingRun", "GPUAllocation", "GPUReading", "StorageSnapshot", "ComputeQuota"} {
		table := f.db.NamingStrategy.TableName(name)
		var records []map[string]any
		recoveryOK(t, f.db.Table(table).Order("rowid").Find(&records).Error)
		if len(records) == 0 {
			t.Fatalf("missing %s", table)
		}
		data, err := json.Marshal(records)
		recoveryOK(t, err)
		sums[table] = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	return sums
}

func (m *recoveryManifest) seedTraining(t *testing.T, f fileFixture, work string, node uint) {
	start := time.Unix(1699999990, 0).UTC()
	end := start.Add(time.Minute)
	dir := model.WorkDirectory{Name: "training", Path: filepath.Join(work, "medai-tianqi-training"), NodeID: node, OwnerID: &m.Alice, IdleSince: &end}
	add := func(row any) { recoveryOK(t, f.db.Create(row).Error) }
	add(&dir)
	run := model.TrainingRun{Run: uuid.NewString(), OwnerID: m.Alice, OwnerSubject: "medai-pulse:user:1", NodeID: node, DirectoryID: dir.ID, InstanceID: 9, Boot: "boot", StartedAt: &start, FinishedAt: &end, Status: "success", LaunchDevices: []string{"one"}, Metadata: model.RunMetadata{DirectionID: "fresh", WorkspaceID: "1"}}
	add(&run)
	allocation := model.GPUAllocation{OwnerID: m.Alice, OwnerSubject: run.OwnerSubject, WorkspaceID: "1", NodeID: node, InstanceID: 9, StartedAt: start, ReleasedAt: &end, Device: "one"}
	add(&allocation)
	add(&model.GPUReading{AllocationID: allocation.ID, Run: "boot", At: start, Memory: ptr(float64(20))})
	add(&model.StorageSnapshot{Day: "2023-11-14", Kind: "workspace", OwnerID: m.Alice, SampledAt: end, UsedBytes: ptr(int64(4096))})
	grant := model.GPUGrant{OwnerID: m.Alice, InstanceID: 9, GPU: 1, StartsAt: start, EndsAt: end, Status: "approved", ReviewerID: m.Legacy}
	add(&grant)
	add(&model.GPUGrantEvent{ActorID: m.Legacy, GrantID: grant.ID, Action: "approve", Reason: "synthetic"})
	add(&model.GPURequest{OwnerID: m.Alice, InstanceID: 10, NodeID: node, Status: "queued", GPUs: 1, AutoStart: true})
	add(&model.GPURequest{OwnerID: m.Alice, InstanceID: 11, NodeID: node, Status: "booked", GPUs: 1, StartsAt: &start, EndsAt: &end})
	add(&model.ShutdownPlan{OwnerID: m.Alice, InstanceID: 10, Revision: "fixture", At: end, Status: "scheduled"})
	recoveryOK(t, service.SetComputeQuota(t.Context(), m.Alice, &model.ComputeAmounts{Instances: 5, Running: 3, CPU: 12, MemoryGiB: 48, GPU: 2}))
	header := fmt.Sprintf(`{"__metadata__":{"run":"%s","step":"7","version":"1"},"w":{"dtype":"U8","shape":[1],"data_offsets":[0,1]}}`, run.Run)
	data := append(append(binary.LittleEndian.AppendUint64(nil, uint64(len(header))), header...), 42)
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	events, err := hex.DecodeString("1a00000000000000129bd82d0900000040fc54d94110072a0d0a0b0a046c6f7373150000803edc831689")
	recoveryOK(t, err)
	prefix := "medai-" + run.Run + ".events/"
	modelPath := "medai-best-" + run.Run + ".safetensors"
	m.Training = trainingBaseline{Run: run.Run, Model: modelPath, Files: map[string]string{}, Size: int64(len(data))}
	for name, b := range map[string][]byte{modelPath: data, prefix + "net-7.safetensors": data, prefix + "net-7.safetensors.sha256": []byte(digest), prefix + "events.out.tfevents.synthetic": events} {
		writeRehearsalFile(t, filepath.Join(dir.Path, name), string(b))
		m.Training.Files[name] = fmt.Sprintf("%x", sha256.Sum256(b))
	}
	index := fmt.Sprintf(`{"run":"%s","step":7,"value":0.25,"metric":"loss","split":"train","direction":"min","source":"net","path":"%s","size":%d,"sha256":"%s"}`, run.Run, modelPath, len(data), digest)
	recoveryOK(t, f.db.Table("training_runs").Where("id = ?", run.ID).UpdateColumn("best_index", index).Error)
	m.Training.Records = ledgerBaseline(t, f)
	// Leave a visible schema difference between upgraded and rolled-back copies.
	recoveryOK(t, f.db.Migrator().DropIndex(&model.TrainingRun{}, "idx_training_runs_owner_id"))
}

func (m recoveryManifest) checkTraining(t *testing.T, f fileFixture, owner, other, work, phase string) {
	b := m.Training
	if f.db.Migrator().HasIndex(&model.TrainingRun{}, "idx_training_runs_owner_id") != (phase == "restore") {
		t.Fatalf("%s: unexpected training owner index", phase)
	}
	for table, sum := range ledgerBaseline(t, f) {
		if sum != b.Records[table] {
			t.Fatalf("%s changed %s", phase, table)
		}
	}
	root := filepath.Join(work, "medai-tianqi-training")
	for path, sum := range b.Files {
		name := filepath.Join(root, path)
		data, err := os.ReadFile(name)
		recoveryOK(t, err)
		info, err := os.Lstat(name)
		recoveryOK(t, err)
		if info.Mode() != 0600 || fmt.Sprintf("%x", sha256.Sum256(data)) != sum {
			t.Fatal(path)
		}
	}
	best := "/instance/training?best=" + b.Run
	series := "/instance/training?series=" + b.Run
	for _, url := range []string{best, series} {
		expectFileResponse(t, f.json("GET", url, other, nil), 7, nil)
	}
	var result service.BestResult
	expectFileResponse(t, f.json("GET", best, owner, nil), 0, &result)
	if !result.Verified || result.Best == nil || result.Best.SHA256 != b.Files[b.Model] || result.Best.Size != b.Size || result.Best.Step != 7 {
		t.Fatal(result)
	}
	download := "/instance/training?artifact=" + b.Run + "&sha256=" + b.Files[b.Model]
	expectFileResponse(t, f.json("GET", download, other, nil), 7, nil)
	response := f.json("GET", download, owner, nil)
	if response.Code != 200 || response.Header().Get("Content-Type") != "application/octet-stream" ||
		int64(response.Body.Len()) != b.Size || fmt.Sprintf("%x", sha256.Sum256(response.Body.Bytes())) != b.Files[b.Model] {
		t.Fatalf("%s: recovered model download differs from baseline", phase)
	}
	var page service.SeriesPage
	expectFileResponse(t, f.json("GET", series, owner, nil), 0, &page)
	if len(page.Points) != 1 || page.Points[0].Value != .25 || len(page.GPU) != 1 || len(page.GPU[0]) != 1 || *page.GPU[0][0].Value != 20 {
		t.Fatal(page)
	}
	t.Logf("%s C5 baseline %+v", phase, b)
	if phase == "restore" {
		// Break only the upgraded copy. Rollback must recover from the sealed snapshot.
		recoveryOK(t, os.WriteFile(filepath.Join(root, b.Model), []byte("damaged"), 0600))
		var broken service.BestResult
		expectFileResponse(t, f.json("GET", best, owner, nil), 0, &broken)
		if broken.Verified {
			t.Fatal("damaged checkpoint accepted")
		}
		expectFileResponse(t, f.json("GET", download, owner, nil), 7, nil)
		recoveryOK(t, f.db.Where("owner_id = ?", m.Alice).Delete(&model.GPUAllocation{}).Error)
	}
}

// Rehearse a rollback with an intact, unexpired proof from a previous engine.
func TestGPURecoveryReopen(t *testing.T) {
	f := newFileFixture(t)
	node := mockGPUNode(t, f)
	member, _ := f.memberLogin(t)(1)
	running := model.TrainingRun{Run: uuid.NewString(), OwnerID: member, OwnerSubject: "medai-pulse:user:1", NodeID: node, InstanceID: 23, Boot: "surviving-boot", Status: "running", Action: "keep", StartedAt: ptr(time.Now().UTC())}
	recoveryOK(t, f.db.Create(&running).Error)
	checkRun := func() {
		t.Helper()
		rows, err := service.ExperimentArchive(t.Context(), member, 0)
		recoveryOK(t, err)
		if len(rows) != 1 || rows[0].Run != running.Run || rows[0].Boot != running.Boot || rows[0].Status != "running" || rows[0].FinishedAt != nil {
			t.Fatal("existing training record changed", rows)
		}
	}
	inst := model.Instance{UserId: ptr(int64(1)), NodeId: ptr(int64(node)), ContainerId: ptr("21"), ContainerStatus: ptr("exited"), WorkDirectoryID: ptr(uint(21)), ProvisionedSpec: &model.ResourceSpec{SystemDiskGb: 20, CpuCores: 4, MemoryGb: 8}}
	inst.ID = 21
	recoveryOK(t, f.db.Create(&inst).Error)
	path := os.Getenv("MEDAI_GPU_INVENTORY_FILE")
	idle, err := os.ReadFile(path)
	recoveryOK(t, err)
	busy := strings.Replace(string(idle), "L20, 0,", "L20, 1024,", 1)
	recoveryOK(t, os.WriteFile(path, []byte(busy), 0600))
	const queue = "/instance/gpuQueue"
	expectFileResponse(t, f.json("POST", queue, f.admin, map[string]any{"action": "join", "requestId": "before", "instanceId": 21, "gpus": 1, "autoStart": true}), 0, nil)
	proofPath := os.Getenv("MEDAI_GPU_PROOF_FILE")
	old, err := os.ReadFile(proofPath)
	recoveryOK(t, err)
	var p service.GPUProof
	recoveryOK(t, json.Unmarshal(old, &p))
	p.Generation = "after-rollback"
	writeGPUFixture(t, ".environment", p.GPUEnvironment)
	recoveryOK(t, os.Remove(proofPath))
	check := func(paused bool, available int64) {
		t.Helper()
		report, err := service.QueueStatus(t.Context(), 1, false)
		recoveryOK(t, err)
		if report.Capacity == nil || report.Capacity.Paused != paused || report.Capacity.Available != available || len(report.Requests) != 1 || !report.Requests[0].AutoStart || report.Requests[0].Status != "queued" || report.Requests[0].HeldAt != nil {
			t.Fatalf("queue %+v capacity %+v", report.Requests, report.Capacity)
		}
	}
	check(true, 0)
	recoveryOK(t, os.WriteFile(path, idle, 0600))
	recoveryOK(t, os.WriteFile(proofPath, old, 0600))
	recoveryOK(t, service.ProcessQueue(t.Context()))
	check(true, 0)
	checkRun()
	other, token := f.tokenFor(t, 888)
	inst.ID, inst.UserId, inst.ContainerId, inst.WorkDirectoryID = 22, ptr(int64(other)), ptr("22"), ptr(uint(22))
	recoveryOK(t, f.db.Create(&inst).Error)
	join := map[string]any{"action": "join", "requestId": "during", "instanceId": 22, "gpus": 1}
	if msg := expectFileResponse(t, f.json("POST", queue, token, join), 7, nil); !strings.Contains(msg, "核验") {
		t.Fatal(msg)
	}
	// Shared proof alone does not renew individual cards.
	p.CheckedAt = time.Now().UTC()
	writeGPUFixture(t, "", p)
	check(false, 0)
	recoveryOK(t, os.WriteFile(path, []byte(busy), 0600))
	p.Cards[0].GPUEnvironment = p.GPUEnvironment
	p.Cards[0].PassedAt = p.CheckedAt
	p.Cards[0].ExpiresAt = p.CheckedAt.Add(24 * time.Hour)
	writeGPUFixture(t, "", p)
	check(false, 0)
	// Withdraw the auto-start request before reopening. Otherwise the queue
	// correctly withholds the first free device for the waiting owner.
	report, err := service.QueueStatus(t.Context(), 1, false)
	recoveryOK(t, err)
	request := report.Requests[0]
	expectFileResponse(t, f.json("POST", queue, f.admin, map[string]any{"action": "cancel", "requestId": "withdraw", "id": request.ID, "version": request.Version}), 0, nil)
	checkFree := func(want int64) {
		t.Helper()
		status, err := service.QueueStatus(t.Context(), 1, false)
		recoveryOK(t, err)
		if status.Capacity == nil || status.Capacity.Paused || status.Capacity.Available != want {
			t.Fatal(status.Capacity)
		}
	}
	checkFree(0)
	recoveryOK(t, os.WriteFile(path, idle, 0600))
	checkFree(1)
	checkRun()
}
