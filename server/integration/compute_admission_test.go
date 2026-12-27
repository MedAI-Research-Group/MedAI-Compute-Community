package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/product"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
)

func (f fileFixture) testComputeAdmission(t *testing.T) {
	if _, err := utils.GetCasbin().AddPolicy("888", "/instance/getAvailableNodes", "GET"); err != nil {
		t.Fatal(err)
	}
	node := computenode.ComputeNode{Cpu: ptr(int64(128)), Memory: ptr(int64(251)), SystemDisk: ptr(int64(50)), DockerAddress: ptr("unix:///var/run/docker.sock"), IsOnShelf: ptr(true)}
	if err := f.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	defer f.db.Model(&node).Update("is_on_shelf", false)
	for _, size := range [][2]int64{{100, 180}, {16, 64}} {
		inst := model.Instance{NodeId: ptr(int64(node.ID)), ContainerStatus: ptr("exited"), SpecMode: model.SpecCustom, CustomSpec: model.CustomSpec{CustomCpuCores: size[0], CustomMemoryGb: size[1], CustomSystemDiskGb: 10}}
		if err := f.db.Create(&inst).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, size := range [][2]int64{{4, 8}, {8, 32}, {16, 64}} {
		preset := product.ProductSpec{CpuCores: &size[0], MemoryGb: &size[1], IsOnShelf: ptr(true)}
		if err := f.db.Create(&preset).Error; err != nil {
			t.Fatal(err)
		}
		var nodes []struct{ AvailableCpu, AvailableMemory, AvailableSystemDisk, AvailableGpu int64 }
		expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/getAvailableNodes?specId=%d", preset.ID), f.admin, "", nil, nil), 0, &nodes)
		if len(nodes) != 1 || nodes[0].AvailableCpu != 128 || nodes[0].AvailableMemory != 251 || nodes[0].AvailableSystemDisk != 30 || nodes[0].AvailableGpu != 0 {
			t.Fatalf("stopped instances should only reserve disk: %+v", nodes)
		}
	}
	const requestID = "aabbccddeeff11223344556677889900"
	previous := model.Instance{Name: ptr("completed"), UserId: ptr(int64(1)), CreationRequestID: requestID}
	if err := f.db.Create(&previous).Error; err != nil {
		t.Fatal(err)
	}
	image := imageregistry.ImageRegistry{Name: ptr("capacity fixture"), IsOnShelf: ptr(true)}
	if err := f.db.Create(&image).Error; err != nil {
		t.Fatal(err)
	}
	msg := expectFileResponse(t, f.json("POST", "/instance/createInstance", f.admin, map[string]any{"imageId": image.ID, "nodeId": node.ID, "name": "too large", "specMode": "custom", "customCpuCores": 1, "customMemoryGb": 252}), 7, nil)
	duplicate := expectFileResponse(t, f.json("POST", "/instance/createInstance", f.admin, map[string]any{"creationRequestId": requestID, "imageId": image.ID, "nodeId": node.ID, "name": "completed", "specMode": "custom", "customCpuCores": 1, "customMemoryGb": 252}), 7, nil)
	if !strings.Contains(duplicate, "重复") {
		t.Fatalf("duplicate reached admission: %s", duplicate)
	}
	if !strings.Contains(msg, "缺少 1 GiB") {
		t.Fatalf("create rejected without shortfall: %s", msg)
	}
}

// Docker's HTTP boundary allows deterministic daemon failures without touching a host.
type admissionDaemon struct {
	sync.Mutex
	states   map[string]string
	failures map[string]bool
	devices  map[string][]string
	policies map[string]string
}

func (d *admissionDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.Lock()
	defer d.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/_ping") {
		w.Header().Set("API-Version", "1.45")
		return
	}
	_, path, _ := strings.Cut(r.URL.Path, "/containers/")
	id, op, _ := strings.Cut(path, "/")
	if d.failures[id+"/"+op] {
		http.Error(w, "unavailable", 500)
		return
	}
	switch op {
	case "json":
		requests := []any{}
		if ids := d.devices[id]; len(ids) > 0 {
			requests = append(requests, map[string]any{"Driver": "nvidia", "DeviceIDs": ids})
		}
		json.NewEncoder(w).Encode(map[string]any{"Id": id, "State": map[string]any{"Status": d.states[id], "Running": d.states[id] == "running"}, "HostConfig": map[string]any{"RestartPolicy": map[string]string{"Name": d.policies[id]}, "DeviceRequests": requests}})
	case "update":
		var update struct{ RestartPolicy struct{ Name string } }
		if err := json.NewDecoder(r.Body).Decode(&update); err != nil {
			http.Error(w, "bad update", 400)
			return
		}
		d.policies[id] = update.RestartPolicy.Name
		fmt.Fprint(w, "{}")
	case "start", "restart":
		d.states[id] = "running"
		w.WriteHeader(204)
	case "stop":
		d.states[id] = "exited"
		w.WriteHeader(204)
	default:
		http.NotFound(w, r)
	}
}

func (f fileFixture) testConcurrentAdmission(t *testing.T) {
	for _, action := range []string{"start", "stop", "restart"} {
		if _, err := utils.GetCasbin().AddPolicy("888", "/instance/"+action+"Instance", "POST"); err != nil {
			t.Fatal(err)
		}
	}
	d := &admissionDaemon{states: map[string]string{"a": "exited", "b": "exited", "c": "running"}, failures: map[string]bool{}, devices: map[string][]string{}, policies: map[string]string{}}
	daemon := httptest.NewServer(d)
	defer daemon.Close()
	node := computenode.ComputeNode{Cpu: ptr(int64(128)), Memory: ptr(int64(251)), UseTls: ptr(false), DockerAddress: ptr(strings.Replace(daemon.URL, "http://", "tcp://", 1)), IsOnShelf: ptr(true)}
	if err := f.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	owner, _ := f.tokenFor(t, 888)
	ids := map[string]uint{}
	for name, size := range map[string][2]int64{"a": {100, 180}, "b": {16, 64}, "c": {4, 8}} {
		inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(node.ID)), Name: ptr(name), ContainerId: ptr(name), ContainerStatus: ptr(d.states[name]), SpecMode: model.SpecCustom, ProvisionedSpec: &model.ResourceSpec{CpuCores: size[0], MemoryGb: size[1]}}
		if err := f.db.Create(&inst).Error; err != nil {
			t.Fatal(err)
		}
		ids[name] = inst.ID
	}
	call := func(action, name string) *httptest.ResponseRecorder {
		return f.call("POST", fmt.Sprintf("/instance/%sInstance?ID=%d", action, ids[name]), f.admin, "", nil, nil)
	}
	type result struct {
		name     string
		response *httptest.ResponseRecorder
	}
	results := make(chan result, 2)
	for _, name := range []string{"a", "b"} {
		go func() { results <- result{name, call("start", name)} }()
	}
	first, second := <-results, <-results
	if d.states[first.name] != "running" {
		first, second = second, first
	}
	expectFileResponse(t, first.response, 0, nil)
	msg := expectFileResponse(t, second.response, 7, nil)
	if d.states[second.name] != "exited" || !strings.Contains(msg, "内存") || !strings.Contains(msg, "1 GiB") {
		t.Fatalf("missing 1 GiB shortfall: %s", msg)
	}
	expectFileResponse(t, call("start", first.name), 0, nil)
	expectFileResponse(t, call("restart", first.name), 0, nil)
	expectFileResponse(t, call("stop", "c"), 0, nil)
	expectFileResponse(t, call("restart", second.name), 0, nil)

	// An unconfirmed stop or failed start must not create a second allocation.
	d.failures[first.name+"/stop"] = true
	expectFileResponse(t, call("stop", first.name), 7, nil)
	expectFileResponse(t, call("start", "c"), 7, nil)
	delete(d.failures, first.name+"/stop")
	d.states[first.name] = "exited"
	d.failures[first.name+"/json"] = true
	expectFileResponse(t, call("start", "c"), 7, nil)
	delete(d.failures, first.name+"/json")
	d.policies[first.name] = "unless-stopped"
	d.failures["c/start"] = true
	if msg := expectFileResponse(t, call("start", "c"), 7, nil); strings.Contains(msg, "资源不足") {
		t.Fatal("daemon recovery did not release exited peer")
	}
	if d.policies[first.name] != "no" {
		t.Fatal("Docker can bypass admission on daemon restart")
	}
	delete(d.failures, "c/start")
	expectFileResponse(t, call("start", first.name), 0, nil)
	expectFileResponse(t, call("stop", first.name), 0, nil)
	expectFileResponse(t, call("start", "c"), 0, nil)

	d.states[first.name] = "unknown"
	if msg := expectFileResponse(t, call("start", first.name), 7, nil); !strings.Contains(msg, "核实") {
		t.Fatalf("unverified state: %s", msg)
	}
	// A remote index-only registration has no verified device identity or isolation evidence.
	gpuNode := computenode.ComputeNode{Cpu: ptr(int64(16)), Memory: ptr(int64(64)), GpuCount: ptr(int64(2)), MemoryCapacity: ptr(int64(24)), UseTls: ptr(false), DockerAddress: node.DockerAddress, IsOnShelf: ptr(true)}
	if err := f.db.Create(&gpuNode).Error; err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"old", "new"} {
		d.states[name] = "exited"
		d.devices[name] = []string{"0"}
		inst := model.Instance{UserId: ptr(int64(owner)), NodeId: ptr(int64(gpuNode.ID)), ContainerId: ptr(name), ContainerStatus: ptr("exited"), GPUDeviceIDs: []string{"0"}, ProvisionedSpec: &model.ResourceSpec{CpuCores: 4, MemoryGb: 8, GpuCount: 1}}
		if err := f.db.Create(&inst).Error; err != nil {
			t.Fatal(err)
		}
		ids[name] = inst.ID
	}
	for _, name := range []string{"new", "old"} {
		if msg := expectFileResponse(t, call("start", name), 7, nil); !strings.Contains(msg, "GPU") || d.states[name] != "exited" {
			t.Fatalf("unverified GPU was admitted: %s", msg)
		}
	}
	d.devices["old"] = []string{"1"}
	expectFileResponse(t, call("restart", "old"), 7, nil)
}
