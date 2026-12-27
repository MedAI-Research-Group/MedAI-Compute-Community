package integration

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/google/uuid"
)

func (f fileFixture) setTestNodeCPU(t *testing.T, node uint, cpu int) {
	t.Helper()
	if err := f.db.Model(&computenode.ComputeNode{}).Where("id = ?", node).Update("cpu", cpu).Error; err != nil {
		t.Fatal(err)
	}
}

func raceRequests[T any](inputs []T, request func(T) *httptest.ResponseRecorder) []*httptest.ResponseRecorder {
	responses := make([]*httptest.ResponseRecorder, len(inputs))
	start := make(chan struct{})
	var workers sync.WaitGroup
	for i, input := range inputs {
		workers.Go(func() {
			<-start
			responses[i] = request(input)
		})
	}
	close(start)
	workers.Wait()
	return responses
}

func (f fileFixture) checkDockerCreateRace(t *testing.T, image, node uint, tokens ...string) {
	f.setTestNodeCPU(t, node, 1)
	defer f.setTestNodeCPU(t, node, 4)
	responses := raceRequests(tokens, func(token string) *httptest.ResponseRecorder {
		return f.json("POST", "/instance/createInstance", token, map[string]any{
			"name": "race-" + uuid.NewString()[:12], "creationRequestId": uuid.NewString(),
			"imageId": image, "nodeId": node, "specMode": "custom",
			"customCpuCores": 1, "customMemoryGb": 1, "customSystemDiskGb": 1,
		})
	})
	var created int
	for i, response := range responses {
		var envelope struct{ Code int }
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Code != 0 {
			if !strings.Contains(expectFileResponse(t, response, 7, nil), "CPU") {
				t.Fatal("expected a node CPU shortfall")
			}
			continue
		}
		var row struct {
			ID            uint
			ContainerName string
		}
		expectFileResponse(t, response, 0, &row)
		t.Cleanup(func() {
			if exec.Command("docker", "inspect", row.ContainerName).Run() == nil {
				dockerOutput(t, "rm", "-f", row.ContainerName)
			}
		})
		if strings.TrimSpace(dockerOutput(t, "inspect", "-f", "{{.State.Status}}", row.ContainerName)) != "running" {
			t.Fatal("winning container did not start")
		}
		created++
		expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", row.ID), tokens[i], "", nil, nil), 0, nil)
	}
	if created != 1 {
		t.Fatalf("expected one Docker allocation, got %d", created)
	}
}

// The peer keeps one CPU throughout. Exercise the personal slot and the node
// CPU independently, then retry the losing request without recreating its data.
func (f fileFixture) checkDockerStartRace(t *testing.T, admin, token string, owner, node uint, targets map[uint]string) {
	limits := func(running, cpu int) {
		limit := map[string]int{"instances": 2, "running": running, "cpu": 2, "memoryGiB": 2, "gpu": 0}
		expectFileResponse(t, f.json("PUT", quotaURL, admin, map[string]any{"ownerId": owner, "limit": limit}), 0, nil)
		f.setTestNodeCPU(t, node, cpu)
	}
	call := func(action string, id uint) *httptest.ResponseRecorder {
		return f.call("POST", fmt.Sprintf("/instance/%s?ID=%d", action, id), token, "", nil, nil)
	}
	for _, scenario := range []struct {
		running, cpu int
		shortfall    string
	}{{1, 4, "同时运行"}, {2, 2, "CPU"}} {
		for id, name := range targets {
			dockerOutput(t, "exec", name, "sh", "-ec", fmt.Sprintf("echo %d >/data/race-check", id))
			expectFileResponse(t, call("stopInstance", id), 0, nil)
		}
		limits(scenario.running, scenario.cpu)
		ids := slices.Collect(maps.Keys(targets))
		responses := raceRequests(ids, func(id uint) *httptest.ResponseRecorder { return call("startContainer", id) })
		var loser uint
		for i, response := range responses {
			state := strings.TrimSpace(dockerOutput(t, "inspect", "-f", "{{.State.Status}}", targets[ids[i]]))
			switch state {
			case "running":
				expectFileResponse(t, response, 0, nil)
			case "exited":
				msg := expectFileResponse(t, response, 7, nil)
				if loser != 0 || !strings.Contains(msg, scenario.shortfall) {
					t.Fatalf("expected exactly one %s rejection", scenario.shortfall)
				}
				loser = ids[i]
			default:
				t.Fatalf("unexpected Docker state %q", state)
			}
		}
		if loser == 0 {
			t.Fatalf("both requests acquired the final %s slot", scenario.shortfall)
		}
		limits(2, 4)
		expectFileResponse(t, call("startContainer", loser), 0, nil)
		for id, name := range targets {
			dockerOutput(t, "exec", name, "sh", "-ec", fmt.Sprintf(`test "$(cat /data/race-check)" = "%d"; rm /data/race-check`, id))
		}
	}
}
