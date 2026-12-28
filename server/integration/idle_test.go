package integration

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

func (f fileFixture) testIdleReminder(t *testing.T) {
	login := f.memberLogin(t)
	id, owner := login(1)
	_, other := login(2)
	inst := model.Instance{UserId: ptr(int64(id)), Name: ptr("private"), ContainerId: ptr("abc"), ContainerStatus: ptr("running")}
	if err := f.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	const url = "/instance/idle"
	policy := map[string]any{"windowMinutes": 1, "idleMinutes": 2, "graceMinutes": 60, "exemptIds": []uint{}}
	expectFileResponse(t, f.json("PUT", url, f.admin, policy), 0, nil)
	read := func(token string) []service.IdleReport {
		var data struct{ Instances []service.IdleReport }
		expectFileResponse(t, f.call("GET", url, token, "", nil, nil), 0, &data)
		return data.Instances
	}
	start := time.Now().Add(-3 * time.Minute)
	sample := func(i int) {
		err := service.RecordActivity(context.Background(), inst, model.ActivitySample{At: start.Add(time.Duration(i) * 30 * time.Second), Run: "boot", CPU: ptr(0.01), IO: ptr(uint64(0)), Tasks: ptr(false), GPUState: "none"})
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 6; i++ {
		sample(i)
	}
	if len(read(owner)) != 0 {
		t.Fatal("early notice")
	}
	sample(6)
	rows := read(owner)
	if len(rows) != 1 || rows[0].Round == "" || rows[0].StopAt != nil || rows[0].Reason == "" || len(read(other)) != 0 {
		t.Fatalf("invalid notices %+v", rows)
	}
	policy["autoStop"] = true
	expectFileResponse(t, f.json("PUT", url, f.admin, policy), 0, nil)
	if len(read(owner)) != 0 {
		t.Fatal("old notice reused when enabling automatic stop")
	}
	inst.ID = 0
	inst.ContainerId = ptr("fresh")
	if err := f.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= 6; i++ {
		sample(i)
	}
	rows = read(owner)
	if len(rows) != 1 || rows[0].StopAt == nil || rows[0].StopAt.Sub(*rows[0].NotifiedAt) != time.Hour {
		t.Fatal("missing stop deadline", rows)
	}
	confirm := fmt.Sprintf("%s?ID=%d", url, inst.ID)
	body := map[string]string{"round": rows[0].Round}
	expectFileResponse(t, f.json("POST", confirm, other, body), 7, nil)
	if len(read(owner)) != 1 {
		t.Fatal("foreign confirmation")
	}
	expectFileResponse(t, f.json("POST", confirm, owner, body), 0, nil)
	if len(read(owner)) != 0 {
		t.Fatal("still notified")
	}
	expectFileResponse(t, f.json("PUT", url, owner, policy), 7, nil)
	expectFileResponse(t, f.json("POST", confirm, owner, body), 7, nil)
	for _, action := range []string{"idle.notify", "idle.confirm"} {
		var page struct {
			List []struct {
				Action, Result, ActorKind, Policy, RequestID string
				OwnerID, InstanceID                          uint
			}
		}
		expectFileResponse(t, f.call("GET", "/hostSystem/audit?action="+action, f.admin, "", nil, nil), 0, &page)
		successes := 0
		for _, event := range page.List {
			if event.InstanceID == inst.ID && event.OwnerID == id && event.Result == "success" && event.Action == action {
				if action == "idle.notify" && (event.ActorKind != "system" || event.Policy != "idle.reminder" || event.RequestID == "") {
					t.Fatal(event)
				}
				successes++
			}
		}
		if successes != 1 {
			t.Fatalf("invalid audit %s %+v", action, page)
		}
	}
}

func (f fileFixture) testIdleRecovery(t *testing.T) {
	ctx := context.Background()
	p := model.IdlePolicy{WindowMinutes: 1, IdleMinutes: 1, GraceMinutes: 1, ExemptIDs: []uint{}}
	if err := service.SetIdlePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	inst := model.Instance{UserId: ptr(int64(9)), ContainerId: ptr("idle"), ContainerStatus: ptr("running")}
	if err := f.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(-24 * time.Hour)
	record := func(change func(*model.ActivitySample)) {
		now = now.Add(30 * time.Second)
		s := model.ActivitySample{At: now, Run: "same", CPU: ptr(0.0), IO: ptr(uint64(0)), Tasks: ptr(false), GPUState: "none"}
		if change != nil {
			change(&s)
		}
		if err := service.RecordActivity(ctx, inst, s); err != nil {
			t.Fatal(err)
		}
	}
	candidate := func(want bool) {
		_, rows, err := service.IdleReports(ctx, 9, now)
		if err != nil || (len(rows) > 0) != want {
			t.Fatalf("want candidate %v: %+v %v", want, rows, err)
		}
	}
	for name, change := range map[string]func(*model.ActivitySample){
		"training or waiting": func(s *model.ActivitySample) { s.Tasks = ptr(true) },
		"missing tasks":       func(s *model.ActivitySample) { s.Tasks = nil },
		"missing gpu":         func(s *model.ActivitySample) { s.GPUState = "missing" },
		"gpu":                 func(s *model.ActivitySample) { s.GPUState = "available"; s.GPUMemory = ptr(0.1) },
		"read/write":          func(s *model.ActivitySample) { s.IO = ptr(uint64(1)) },
		"cpu":                 func(s *model.ActivitySample) { s.CPU = ptr(2.0) },
		"restart":             func(s *model.ActivitySample) { s.Run = "new" },
		"missing cpu":         func(s *model.ActivitySample) { s.CPU = nil },
	} {
		t.Log(name)
		for i := 0; i < 6; i++ {
			record(nil)
		}
		candidate(true)
		record(change)
		candidate(false)
	}
	for i := 0; i < 6; i++ {
		record(nil)
	}
	candidate(true)
	now = now.Add(time.Minute)
	candidate(false)
	record(nil)
	candidate(false)
	for i := 0; i < 5; i++ {
		record(nil)
	}
	candidate(true)
	_, before, err := service.IdleReports(ctx, 9, now)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	review, err := service.ReviewIdle(ctx, inst, before[0].Round, model.ActivitySample{At: now, Run: "same", CPU: ptr(0.0), IO: ptr(uint64(0)), Tasks: ptr(true), GPUState: "none"})
	if err != nil || review.Round != "" {
		t.Fatal("active on final review", review, err)
	}
	candidate(false)
	for i := 0; i < 5; i++ {
		record(nil)
	}
	candidate(true)
	done := service.OpenActivitySession(inst.ID)
	candidate(false)
	_, reports, err := service.IdleReports(ctx, 0, time.Now())
	if err != nil || reports[len(reports)-1].Sessions != 1 {
		t.Fatal("missing session", err)
	}
	done()
	candidate(false)
	p.ExemptIDs = []uint{inst.ID}
	if err := service.SetIdlePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		record(nil)
	}
	candidate(false)
}

func (f fileFixture) testIdleStop(t *testing.T) {
	owner, token := f.memberLogin(t)(3)
	type usage struct{ Used, Reserved struct{ Instances, CPU int } }
	readUsage := func() usage {
		var quota struct{ Accounts []usage }
		expectFileResponse(t, f.call("GET", quotaURL, token, "", nil, nil), 0, &quota)
		if len(quota.Accounts) != 1 {
			t.Fatal(quota)
		}
		return quota.Accounts[0]
	}
	before := readUsage()
	ctx := context.Background()
	var mu sync.Mutex
	var confirming service.IdleReport
	stops := map[string]int{}
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.45")
			return
		}
		_, path, _ := strings.Cut(r.URL.Path, "/containers/")
		id, op, _ := strings.Cut(path, "/")
		switch op {
		case "json":
			if id == "failed" && stops[id] > 0 {
				http.Error(w, "unknown", 500)
				return
			}
			if stops[id] > 0 && id != "failed" {
				fmt.Fprint(w, `{"State":{"Status":"exited"},"HostConfig":{}}`)
				return
			}
			if id == "changed" {
				id = "wrong"
			}
			fmt.Fprintf(w, `{"Id":"%s","State":{"Running":true,"Status":"running","Pid":42,"StartedAt":"boot"},"Path":"/bin/sleep","Args":["infinity"],"HostConfig":{}}`, id)
		case "top":
			if id == "confirmed" {
				resp := f.json("POST", fmt.Sprintf("/instance/idle?ID=%d", confirming.InstanceID), token, confirming)
				if !strings.Contains(resp.Body.String(), `"code":0`) {
					t.Errorf("confirmation during sampling: %s", resp.Body)
				}
			}
			if id == "training" {
				fmt.Fprint(w, `{"Processes":[["42","1","sleep"],["43","42","python"]]}`)
				return
			}
			fmt.Fprint(w, `{"Processes":[["42","1","sleep"]]}`)
		case "stats":
			if id == "missing" {
				http.Error(w, "missing", 500)
				return
			}
			fmt.Fprint(w, `{"cpu_stats":{"cpu_usage":{"total_usage":3000000}},"blkio_stats":{"io_service_bytes_recursive":[]}}`)
		case "stop":
			stops[id]++
			if id == "failed" {
				http.Error(w, "failed", 500)
				return
			}
			w.WriteHeader(204)
		default:
			http.NotFound(w, r)
		}
	}))
	defer daemon.Close()
	node := computenode.ComputeNode{UseTls: ptr(false), DockerAddress: ptr(strings.Replace(daemon.URL, "http://", "tcp://", 1))}
	if err := f.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	p := model.IdlePolicy{WindowMinutes: 1, IdleMinutes: 1, GraceMinutes: 1, ExemptIDs: []uint{}}
	if err := service.SetIdlePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	seed := func(name string, end time.Time) service.IdleReport {
		inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(node.ID)), ContainerId: ptr(name), ContainerStatus: ptr("running"), ProvisionedSpec: &model.ResourceSpec{CpuCores: 4, MemoryGb: 8}}
		if err := f.db.Create(&inst).Error; err != nil {
			t.Fatal(err)
		}
		for i := 6; i >= 0; i-- {
			if i == 0 {
				break
			}
			if err := service.RecordActivity(ctx, inst, model.ActivitySample{At: end.Add(-time.Duration(i) * 30 * time.Second), Run: "boot", CPU: ptr(0.0), CPUTime: ptr(uint64(3000000)), IO: ptr(uint64(0)), Tasks: ptr(false), GPUState: "none"}); err != nil {
				t.Fatal(err)
			}
		}
		_, rows, err := service.IdleReports(ctx, owner, end)
		for _, r := range rows {
			if r.InstanceID == inst.ID {
				return r
			}
		}
		t.Fatal("missing candidate", name, err)
		return service.IdleReport{}
	}
	var batch []service.IdleReport
	for _, name := range []string{"quiet", "training", "missing", "failed", "confirmed", "changed"} {
		batch = append(batch, seed(name, time.Now().Add(-time.Second)))
	}
	mu.Lock()
	confirming = batch[4]
	mu.Unlock()
	const url = "/instance/idleStop"
	expectFileResponse(t, f.json("POST", url, token, batch), 7, nil)
	var results []struct {
		InstanceID     uint
		Status, Reason string
	}
	resp := f.json("POST", url, f.admin, batch)
	expectFileResponse(t, resp, 0, &results)
	if len(results) != 6 {
		t.Fatal(results)
	}
	for i, want := range []string{"stopped", "skipped", "skipped", "failed", "skipped", "skipped"} {
		if results[i].Status != want || results[i].Reason == "" || results[i].InstanceID != batch[i].InstanceID {
			t.Fatal(results)
		}
	}
	var page struct {
		List []struct {
			ActorKind, Result, Reason    string
			ActorID, OwnerID, InstanceID uint
		}
	}
	expectFileResponse(t, f.call("GET", "/hostSystem/audit?requestId="+resp.Header().Get("X-Request-ID"), f.admin, "", nil, nil), 0, &page)
	if len(page.List) != 6 {
		t.Fatal(page)
	}
	for _, e := range page.List {
		if e.ActorKind != "admin" || e.ActorID == 0 || e.OwnerID != owner || e.InstanceID == 0 || e.Reason == "" {
			t.Fatal(e)
		}
	}
	expectFileResponse(t, f.json("POST", url, f.admin, batch), 0, nil)
	mu.Lock()
	if len(stops) != 2 || stops["quiet"] != 1 || stops["failed"] != 1 {
		t.Fatal(stops)
	}
	mu.Unlock()
	after := readUsage()
	if after.Used.Instances-before.Used.Instances != 6 || after.Used.CPU-before.Used.CPU != 16 || after.Reserved.CPU-before.Reserved.CPU != 4 {
		t.Fatal("incorrect release", before, after)
	}
	end := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return end }
	seed("disabled", end)
	if err := service.RunIdleStops(ctx, clock); err != nil {
		t.Fatal(err)
	}
	p.AutoStop = true
	if err := service.SetIdlePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	auto := seed("auto", end)
	end = end.Add(-time.Nanosecond)
	if err := service.RunIdleStops(ctx, clock); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(stops) != 2 {
		t.Fatal("disabled or early stop", stops)
	}
	mu.Unlock()
	end = end.Add(time.Nanosecond)
	if err := service.RunIdleStops(ctx, clock); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if stops["auto"] != 1 {
		t.Fatal("not stopped at deadline", stops)
	}
	mu.Unlock()
	var events struct {
		List []struct {
			ActorKind, Policy, Result, Action string
			InstanceID, OwnerID               uint
		}
	}
	expectFileResponse(t, f.call("GET", fmt.Sprintf("/hostSystem/audit?instanceId=%d&action=idle.stop", auto.InstanceID), f.admin, "", nil, nil), 0, &events)
	if len(events.List) != 1 || events.List[0].ActorKind != "system" || events.List[0].Policy != "idle.v1" || events.List[0].Result != "success" || events.List[0].OwnerID != owner {
		t.Fatal(events)
	}
}

// Only opt in on an isolated Docker node with a local image containing GNU sleep.
func (f fileFixture) testIdleDocker(t *testing.T) {
	image := os.Getenv("MEDAI_TEST_IDLE_IMAGE")
	if image == "" {
		t.Skip("requires isolated Docker test image")
	}
	ctx := context.Background()
	owner, _ := f.tokenFor(t, 9002)
	const host = "unix:///var/run/docker.sock"
	docker := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", append([]string{"--host", host}, args...)...).Output()
		if err != nil {
			t.Fatalf("docker %s: %v %s", args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	node := computenode.ComputeNode{DockerAddress: ptr(host), UseTls: ptr(false)}
	if err := f.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.SetIdlePolicy(ctx, model.IdlePolicy{WindowMinutes: 1, IdleMinutes: 1, GraceMinutes: 1, ExemptIDs: []uint{}}); err != nil {
		t.Fatal(err)
	}
	for _, training := range []bool{true, false} {
		id := docker("run", "--pull=never", "--init", "--cap-drop=ALL", "--network=none", "--user=65534:65534", "-d", "--entrypoint", "sleep", image, "infinity")
		t.Cleanup(func() { docker("rm", "-f", id) })
		inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(node.ID)), ContainerId: &id, ContainerStatus: ptr("running"), ProvisionedSpec: &model.ResourceSpec{CpuCores: 1, MemoryGb: 1}}
		if err := f.db.Create(&inst).Error; err != nil {
			t.Fatal(err)
		}
		// Accelerate only the observation window. The execution checks live Docker again.
		stats, err := (&service.DockerService{}).GetContainerStats(ctx, &node, id, false)
		if err != nil {
			t.Fatal(err)
		}
		sample := service.SampleActivity(ctx, &node, id, 0, stats)
		if sample.Tasks == nil || *sample.Tasks || sample.IO == nil || sample.CPUTime == nil {
			t.Fatalf("incomplete real sample %+v", sample)
		}
		for i := 4; i >= 0; i-- {
			s := sample
			s.At = sample.At.Add(-time.Duration(i) * 30 * time.Second)
			if err := service.RecordActivity(ctx, inst, s); err != nil {
				t.Fatal(err)
			}
		}
		_, rows, err := service.IdleReports(ctx, owner, time.Now())
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		if training {
			docker("exec", "-d", id, "sleep", "600")
		}
		var results []service.IdleOutcome
		expectFileResponse(t, f.json("POST", "/instance/idleStop", f.admin, rows), 0, &results)
		want, status := "stopped", "exited"
		if training {
			want, status = "skipped", "running"
		}
		if len(results) != 1 || results[0].Status != want || docker("inspect", "-f", "{{.State.Status}}", id) != status {
			t.Fatal("unexpected Docker result", training, results)
		}
		_, rows, err = service.IdleReports(ctx, owner, time.Now())
		if err != nil || len(rows) != 0 {
			t.Fatal("activity did not cancel notice", rows, err)
		}
	}
}

func TestIdleRuntime(t *testing.T) {
	python, withInit, waiting := false, false, false
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			fmt.Fprint(w, "OK")
		case strings.HasSuffix(r.URL.Path, "/json"):
			fmt.Fprintf(w, `{"Id":"abc","HostConfig":{"Init":%t},"State":{"Running":true,"Status":"running","Pid":42,"StartedAt":"2026-01-01T00:00:00Z"},"Path":"/bin/sleep","Args":["infinity"]}`, withInit)
		case strings.HasSuffix(r.URL.Path, "/stats"):
			fmt.Fprint(w, `{"cpu_stats":{"cpu_usage":{"total_usage":3000000}},"blkio_stats":{"io_service_bytes_recursive":[{"op":"Read","value":100},{"op":"Write","value":5}]}}`)
		case strings.HasSuffix(r.URL.Path, "/top"):
			rows := `["42","1","sleep"]`
			if withInit {
				rows = `["43","42","sleep"],["42","1","docker-init"]`
			} else if python {
				rows = `["42","1","python"]`
			}
			if waiting {
				rows += `,["44","42","python"]`
			}
			fmt.Fprintf(w, `{"Titles":["PID","PPID","COMMAND"],"Processes":[%s]}`, rows)
		default:
			http.NotFound(w, r)
		}
	}))
	defer daemon.Close()
	node := computenode.ComputeNode{DockerAddress: ptr(strings.Replace(daemon.URL, "http://", "tcp://", 1))}
	collect := func() model.ActivitySample {
		return service.SampleActivity(context.Background(), &node, "abc", 0, &service.ContainerStats{CPUUsagePercentRaw: 0.5})
	}
	s := collect()
	if s.Tasks == nil || *s.Tasks || s.IO == nil || *s.IO != 105 || s.CPU == nil || *s.CPU != 0.5 || s.GPUState != "none" || s.Run == "" {
		t.Fatalf("missing activity %+v", s)
	}
	python = true
	s = collect()
	if s.Tasks == nil || !*s.Tasks {
		t.Fatal("waiting task missed")
	}
	withInit = true
	if s = collect(); s.Tasks == nil || *s.Tasks {
		t.Fatal("Docker init counted as a training task")
	}
	waiting = true
	if s = collect(); s.Tasks == nil || !*s.Tasks {
		t.Fatal("waiting task behind Docker init missed")
	}
	s = service.SampleActivity(context.Background(), &node, "abc", 1, &service.ContainerStats{GPUMemorySizeGB: 8})
	if s.GPUState != "missing" {
		t.Fatal("limit treated as measured usage")
	}
	stats := &service.ContainerStats{GPUMemorySizeGB: 8, GPUDevices: 1, GPUUtilization: ptr(74.0)}
	s = service.SampleActivity(context.Background(), &node, "abc", 1, stats)
	if s.GPUState != "available" || s.GPU == nil || *s.GPU != 74 {
		t.Fatal("missing GPU utilization")
	}
	s = service.SampleActivity(context.Background(), &node, "abc", 2, stats)
	if s.GPUState != "missing" {
		t.Fatal("partial GPU sampling accepted")
	}
}

func TestIdleGPUReview(t *testing.T) {
	f := newFileFixture(t)
	ctx := context.Background()
	owner, token := f.memberLogin(t)(1)
	now := time.Now()
	p, _, err := service.IdleReports(ctx, 0, now)
	if err != nil || p.WindowMinutes != 5 || p.IdleMinutes != 25 || p.GraceMinutes != 30 || p.AutoRelease || p.AutoStop {
		t.Fatal(p, err)
	}
	p.AutoRelease = true
	expectFileResponse(t, f.json("PUT", "/instance/idle", f.admin, p), 0, nil)
	var gpu uint
	for _, name := range []string{"gpu", "cpu", "waiting"} {
		inst := model.Instance{UserId: ptr(int64(owner)), ContainerId: ptr(name), ContainerStatus: ptr("running")}
		if err := f.db.Create(&inst).Error; err != nil {
			t.Fatal(err)
		}
		if name == "gpu" {
			gpu = inst.ID
		}
		for i := 60; i >= 0; i-- {
			sample := model.ActivitySample{At: now.Add(-time.Duration(i) * 30 * time.Second), Run: "boot", CPU: ptr(0.01), IO: ptr(uint64(0)), Tasks: ptr(name == "waiting"), GPUState: "none"}
			if name != "cpu" {
				sample.GPUState = "available"
				sample.GPU = ptr(0.0)
				sample.GPUMemory = ptr(0.0)
			}
			if err := service.RecordActivity(ctx, inst, sample); err != nil {
				t.Fatal(err)
			}
		}
	}
	var data struct{ Instances []service.IdleReport }
	expectFileResponse(t, f.call("GET", "/instance/idle", token, "", nil, nil), 0, &data)
	if len(data.Instances) != 2 {
		t.Fatal(data)
	}
	for _, r := range data.Instances {
		if r.InstanceID == gpu {
			if !r.Release || !r.GPUIdle || r.StopAt == nil || r.StopAt.Sub(*r.NotifiedAt) != 30*time.Minute {
				t.Fatal(r)
			}
		} else if r.StopAt != nil || r.Release {
			t.Fatal("release policy scheduled CPU shutdown", r)
		}
	}
}

func TestIdleGPUReviewProtectsRecentWork(t *testing.T) {
	f := newFileFixture(t)
	ctx := context.Background()
	owner, _ := f.memberLogin(t)(1)
	p := model.IdlePolicy{WindowMinutes: 1, IdleMinutes: 1, GraceMinutes: 1, ExemptIDs: []uint{}}
	if err := service.SetIdlePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	for _, work := range []string{"cpu burst", "counter reset", "disk write", "claimed training", "brief session"} {
		t.Run(work, func(t *testing.T) {
			inst := model.Instance{UserId: ptr(int64(owner)), ContainerId: ptr(work), ContainerStatus: ptr("running")}
			if err := f.db.Create(&inst).Error; err != nil {
				t.Fatal(err)
			}
			now := time.Now().Add(-time.Second)
			s := model.ActivitySample{Run: "boot", CPU: ptr(0.0), CPUTime: ptr(uint64(100)), IO: ptr(uint64(0)),
				Tasks: ptr(false), GPUState: "available", GPU: ptr(0.0), GPUMemory: ptr(0.0)}
			for i := 4; i >= 0; i-- {
				s.At = now.Add(-time.Duration(i) * 30 * time.Second)
				if err := service.RecordActivity(ctx, inst, s); err != nil {
					t.Fatal(err)
				}
			}
			_, rows, err := service.IdleReports(ctx, owner, now)
			if err != nil || len(rows) != 1 || rows[0].InstanceID != inst.ID {
				t.Fatal(rows, err)
			}
			s.At = now.Add(time.Second)
			switch work {
			case "cpu burst":
				s.CPUTime = ptr(uint64(100 + 10_000_000)) // 1% of a core despite an instantaneous zero
			case "counter reset":
				s.CPUTime = ptr(uint64(0))
			case "disk write":
				s.IO = ptr(uint64(4096))
			case "claimed training":
				if err := f.db.Create(&model.TrainingRun{InstanceID: inst.ID, Claimed: true}).Error; err != nil {
					t.Fatal(err)
				}
			case "brief session":
				closeSession := service.OpenActivitySession(inst.ID)
				closeSession()
			}
			r, err := service.ReviewIdle(ctx, inst, rows[0].Round, s)
			if err != nil || r.Round != "" || !r.GPUIdle {
				t.Fatalf("idle GPU must not override recent work: %+v %v", r, err)
			}
		})
	}
}

func TestGPUIdleRenewal(t *testing.T) {
	f := newFileFixture(t)
	owner, token := f.memberLogin(t)(1)
	inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(7)), ContainerId: ptr("idle-gpu"), ContainerStatus: ptr("running")}
	if err := f.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	url := fmt.Sprintf("/instance/idle?ID=%d", inst.ID)
	at := time.Now().Add(-time.Second)
	a := model.Activity{InstanceID: inst.ID, OwnerID: owner, ContainerID: "idle-gpu", History: []model.ActivitySample{{At: at, Run: "run", GPUState: "available", GPU: ptr(0.0), GPUMemory: ptr(0.0)}}}
	confirm := func(round string, want int) {
		a.Round = round
		a.Delivered = true
		a.NotifiedAt = &at
		if err := f.db.Save(&a).Error; err != nil {
			t.Fatal(err)
		}
		expectFileResponse(t, f.json("POST", url, token, map[string]string{"round": round}), want, nil)
		if err := f.db.First(&a, inst.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	waiting := model.GPURequest{OwnerID: 1, NodeID: 7, Status: "queued", GPUs: 1}
	if err := f.db.Create(&waiting).Error; err != nil {
		t.Fatal(err)
	}
	confirm("waiting", 7)
	if a.Round != "waiting" {
		t.Fatal("denial discarded active reminder")
	}
	if err := f.db.Delete(&waiting).Error; err != nil {
		t.Fatal(err)
	}
	confirm("free", 0)
	confirm("again", 7)
	a.History[0].Run = "restart"
	confirm("fresh", 0)
}
