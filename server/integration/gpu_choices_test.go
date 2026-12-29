package integration

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

func TestPausedGPURejectsStaleChoices(t *testing.T) {
	f := newContentionFixture(t, 1)
	a := f.members[0]
	f.free(t, 2)
	options := func() []service.GPUOption {
		t.Helper()
		var cards []service.GPUOption
		path := fmt.Sprintf("/instance/gpuOptions?instanceId=%d", a.id)
		expectFileResponse(t, f.call("GET", path, a.token, "", nil, nil), 0, &cards)
		return cards
	}
	cards := options()
	pick := cards[0].GPUChoice
	pause := service.GPUOperation{NodeID: f.node, ControlKey: pick.Key, Action: "pause", Reason: "test"}
	expectFileResponse(t, f.json("POST", gpuAdminPath, f.admin, pause), 0, nil)
	if slices.ContainsFunc(options(), func(c service.GPUOption) bool { return c.Key == pick.Key }) {
		t.Fatal("paused GPU still offered for new applications")
	}
	req := service.SwitchRequest{Action: "preview", GPUs: ptr(int64(1)), InstanceID: a.id, GPUChoices: []model.GPUChoice{pick}}
	expectFileResponse(t, f.json("POST", "/instance/switchSpec", a.token, req), 7, nil)
	f.change(t, a, service.QueueInput{Action: "join", RequestID: "paused", GPUs: 1, GPUChoices: req.GPUChoices}, 7)
	req.GPUChoices = []model.GPUChoice{cards[1].GPUChoice}
	expectFileResponse(t, f.json("POST", "/instance/switchSpec", a.token, req), 0, nil)
}

func TestGPUChoicesPreviewAndQueue(t *testing.T) {
	f := newContentionFixture(t, 2)
	a, b := f.members[0], f.members[1]
	f.free(t, 2)
	options := func(m contender) []service.GPUOption {
		t.Helper()
		var cards []service.GPUOption
		path := fmt.Sprintf("/instance/gpuOptions?instanceId=%d", m.id)
		response := f.call("GET", path, m.token, "", nil, nil)
		expectFileResponse(t, response, 0, &cards)
		if len(cards) != 8 || strings.Contains(response.Body.String(), "GPU-12345678") {
			t.Fatal("missing choices or hardware identifiers exposed")
		}
		return cards
	}
	path := fmt.Sprintf("/instance/gpuOptions?instanceId=%d", a.id)
	expectFileResponse(t, f.call("GET", path, b.token, "", nil, nil), 7, nil)
	cards := options(a)
	pick := []model.GPUChoice{cards[1].GPUChoice}
	req := service.SwitchRequest{Action: "preview", GPUs: ptr(int64(1)), InstanceID: a.id, GPUChoices: pick}
	const route = "/instance/switchSpec"
	var preview service.SwitchPreview
	expectFileResponse(t, f.json("POST", route, a.token, req), 0, &preview)
	other := options(b)
	if other[1].State != "reserved" || other[0].State != "available" {
		t.Fatal("preview must hold the specific GPU")
	}
	req.Action, req.Token = "confirm", preview.Token
	req.GPUChoices = []model.GPUChoice{cards[0].GPUChoice}
	if msg := expectFileResponse(t, f.json("POST", route, a.token, req), 7, nil); !strings.Contains(msg, "重新预览") {
		t.Fatal(msg)
	}
	f.free(t, 1)
	f.change(t, a, service.QueueInput{Action: "join", RequestID: "pin", GPUs: 1, GPUChoices: pick}, 0)
	f.tick(t)
	if q := f.request(t, a, "queued"); !slices.Equal(q.GPUChoices, pick) {
		t.Fatal("queue lost selection")
	}
	if options(b)[0].State != "available" {
		t.Fatal("waiting for a busy GPU must leave other cards free")
	}
	f.free(t, 2)
	f.tick(t)
	f.request(t, a, "held")
	other = options(b)
	if other[0].State != "available" || other[1].State != "reserved" {
		t.Fatal("arrival held the wrong GPU")
	}
}

func TestGPUChoicesBookingConflict(t *testing.T) {
	f := newContentionFixture(t, 2)
	f.free(t, 3)
	a, b := f.members[0], f.members[1]
	var cards []service.GPUOption
	path := fmt.Sprintf("/instance/gpuOptions?nodeId=%d", f.node)
	expectFileResponse(t, f.call("GET", path, a.token, "", nil, nil), 0, &cards)
	if len(cards) < 3 {
		t.Fatal(cards)
	}
	start := time.Now().UTC().Add(time.Hour)
	end := start.Add(time.Hour)
	book := service.QueueInput{Action: "book", GPUs: 1, StartsAt: &start, EndsAt: &end, RequestID: "first", GPUChoices: []model.GPUChoice{cards[2].GPUChoice}}
	f.change(t, a, book, 0)
	book.RequestID = "overlap"
	f.change(t, b, book, 7)
	book.GPUChoices = []model.GPUChoice{cards[1].GPUChoice}
	book.RequestID = "different"
	f.change(t, b, book, 0)
}
