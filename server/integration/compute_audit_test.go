package integration

import (
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/audit"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
)

func TestModelComputeAudit(t *testing.T) {
	f := newFileFixture(t)
	t.Setenv("EVAL_DATASETS_ROOT", t.TempDir())
	login := f.memberLogin(t)
	owner, member := login(1)
	_, other := login(2)
	const secret = "private-audit-marker"
	seedMountedWeight(t, f.db, owner, 31, 42, secret)
	check := func(res *httptest.ResponseRecorder, action, result, target string) {
		t.Helper()
		id := res.Header().Get("X-Request-ID")
		var page struct{ List []system.ComputeEvent }
		query := f.call("GET", "/hostSystem/audit?requestId="+id, f.admin, "", nil, nil)
		expectFileResponse(t, query, 0, &page)
		if id == "" || len(page.List) != 1 || strings.Contains(query.Body.String(), secret) || strings.Contains(query.Body.String(), "weight.pt") {
			t.Fatal(query.Body.String())
		}
		e := page.List[0]
		if e.RequestID != id || e.Action != action || e.Result != result || e.OwnerID != owner || e.Target != target {
			t.Fatalf("unexpected %s event: %+v", action, e)
		}
	}
	const version = "model/31/version/42"
	in := modellibrary.Application{VersionID: 42, Source: secret, License: "CC0", Purpose: "training", Restrictions: "none"}
	res := f.json("POST", "/models/reviews", other, in)
	expectFileResponse(t, res, 7, nil)
	check(res, "model.apply", "denied", version)
	var review modellibrary.Review
	res = f.json("POST", "/models/reviews", member, in)
	expectFileResponse(t, res, 0, &review)
	target := fmt.Sprintf("%s/review/%d", version, review.ID)
	check(res, "model.apply", "success", target)
	for _, name := range []string{"weight.pt", secret + "/weight.pt"} {
		res = f.call("GET", fmt.Sprintf("/models/reviews/file?id=%d&path=%s", review.ID, name), f.admin, "", nil, nil)
		result := "success"
		if name != "weight.pt" {
			expectFileResponse(t, res, 7, nil)
			result = "denied"
		} else if res.Body.String() != secret {
			t.Fatal("unexpected verification response")
		}
		sum := sha256.Sum256([]byte(name))
		check(res, "model.verify", result, fmt.Sprintf("%s/%x", target, sum[:12]))
	}
	res = f.json("POST", "/models/reviews/decision", f.admin, map[string]any{"id": review.ID, "action": "reject", "reason": secret})
	expectFileResponse(t, res, 0, nil)
	check(res, "model.review", "success", target)
	res = f.json("DELETE", "/models", member, map[string]any{"modelId": 31, "versionId": 42, "confirm": true})
	expectFileResponse(t, res, 0, nil)
	check(res, "model.delete", "success", version)
}

func (f fileFixture) testComputeAudit(t *testing.T) {
	expectFileResponse(t, f.change("POST", "create", map[string]string{"path": "audit-test"}), 0, nil)
	const endpoint = "/hostSystem/audit"
	result := f.change("DELETE", "delete", map[string]string{"path": "audit-test", "token": "secret-marker"})
	expectFileResponse(t, result, 0, nil)
	var page struct {
		Total int
		List  []struct {
			ActorID, OwnerID, InstanceID                 uint
			RequestID, Action, Result, Target, ActorKind string
		}
	}
	res := f.call("GET", fmt.Sprintf("%s?instanceId=%d&action=file.delete&result=success", endpoint, f.id), f.admin, "", nil, nil)
	expectFileResponse(t, res, 0, &page)
	if page.Total != 1 || len(page.List) != 1 || strings.Contains(res.Body.String(), "secret-marker") {
		t.Fatal(res.Body.String())
	}
	e := page.List[0]
	if e.ActorID == 0 || e.ActorID != e.OwnerID || e.ActorKind != "admin" || e.InstanceID != f.id || e.RequestID == "" || e.RequestID != result.Header().Get("X-Request-ID") || e.Target == "" {
		t.Fatal(res.Body.String())
	}
	t.Run("denials", f.testComputeAuditDenials)
	t.Run("sensitive operations", f.testAuditSensitive)
	t.Run("policy", f.testAuditPolicy)
}

func (f fileFixture) testComputeAuditDenials(t *testing.T) {
	id, member := f.tokenFor(t, 9002)
	const endpoint = "/hostSystem/audit"
	expectFileResponse(t, f.call("GET", endpoint, member, "", nil, nil), 7, nil)
	for _, alias := range []string{"startInstance", "startContainer"} {
		expectFileResponse(t, f.call("POST", fmt.Sprintf("/instance/%s?ID=%d", alias, f.id), member, "", nil, map[string]string{"X-User-Id": "222", "X-Request-ID": "token-secret"}), 7, nil)
	}
	var page struct {
		Total int
		List  []struct {
			ActorID, OwnerID, InstanceID uint
			RequestID, Reason            string
		}
	}
	res := f.call("GET", fmt.Sprintf("%s?account=%d&action=instance.start&result=denied", endpoint, id), f.admin, "", nil, nil)
	expectFileResponse(t, res, 0, &page)
	if page.Total != 2 || page.List[0].ActorID != id || page.List[0].OwnerID == id || page.List[0].OwnerID == 0 || page.List[0].Reason == "" || page.List[0].RequestID == page.List[1].RequestID || strings.Contains(res.Body.String(), "token-secret") {
		t.Fatal(res.Body.String())
	}
	expectFileResponse(t, f.change("DELETE", "delete", map[string]string{"path": "missing"}), 7, nil)
	res = f.call("GET", endpoint+"?result=failure&start=2020-01-01T00:00:00Z", f.admin, "", nil, nil)
	expectFileResponse(t, res, 0, &page)
	if page.Total != 1 || page.List[0].Reason == "" {
		t.Fatal(res.Body.String())
	}
}

func (f fileFixture) testAuditSensitive(t *testing.T) {
	id, member := f.tokenFor(t, 9002)
	const secret = "sensitive-marker"
	for _, op := range []struct {
		method, path, action string
		body                 any
	}{
		{"PUT", "/productSpec/updateProductSpec", "spec.update", map[string]any{"ID": 38, "name": secret}},
		{"POST", "/instance/resetPassword", "credential.reset", map[string]any{"id": f.id, "sshPassword": secret}},
		{"PUT", "/instance/updateInstance", "instance.update", map[string]any{"ID": f.id, "remark": secret}},
		{"GET", fmt.Sprintf("/instance/terminal?ID=%d&token=%s", f.id, secret), "terminal.connect", nil},
		{"DELETE", fmt.Sprintf("/instance/deleteInstanceByIds?IDs[]=%d&IDs[]=%d", f.id, f.id), "instance.delete", nil},
		{"GET", "/datasets/files/content?path=" + secret, "dataset.access", nil},
	} {
		result := f.json(op.method, op.path, member, op.body)
		expectFileResponse(t, result, 7, nil)
		var page struct {
			List []struct {
				Action              string
				ActorID, InstanceID uint
			}
		}
		res := f.call("GET", "/hostSystem/audit?result=denied&requestId="+result.Header().Get("X-Request-ID"), f.admin, "", nil, nil)
		expectFileResponse(t, res, 0, &page)
		if len(page.List) != 1 || page.List[0].Action != op.action || page.List[0].ActorID != id || (op.action != "dataset.access" && op.action != "spec.update" && page.List[0].InstanceID != f.id) || strings.Contains(res.Body.String(), secret) {
			t.Fatal(op.action, res.Body.String())
		}
	}
	body := map[string]any{"creationRequestId": "audit-create", "imageId": 99, "nodeId": 99, "name": secret, "mountedDatasets": []string{"private:" + secret}, "sshPassword": "x"}
	body["modelVersionIds"] = []uint{1571, 1571}
	body["mountedDatasets"] = []string{"private:" + secret, "private:@v/123", "public:@v/42", "public:@v/42/" + secret}
	denied := f.json("POST", "/instance/createInstance", member, body)
	expectFileResponse(t, denied, 7, nil)
	models := f.call("GET", "/hostSystem/audit?result=denied&action=model.mount&requestId="+denied.Header().Get("X-Request-ID"), f.admin, "", nil, nil)
	if strings.Count(models.Body.String(), "model/version/1571") != 1 || strings.Contains(models.Body.String(), secret) {
		t.Fatalf("missing or unsafe model audit: %s", models.Body.String())
	}
	mounts := f.call("GET", "/hostSystem/audit?result=denied&action=dataset.mount&requestId="+denied.Header().Get("X-Request-ID"), f.admin, "", nil, nil)
	if !strings.Contains(mounts.Body.String(), "dataset/private/version/123") || !strings.Contains(mounts.Body.String(), "dataset/public/version/42") || strings.Contains(mounts.Body.String(), secret) {
		t.Fatal(mounts.Body.String())
	}
	result := f.json("POST", "/instance/createInstance", f.admin, body)
	expectFileResponse(t, result, 7, nil)
	res := f.call("GET", "/hostSystem/audit?requestId="+result.Header().Get("X-Request-ID"), f.admin, "", nil, nil)
	if !strings.Contains(res.Body.String(), "instance.create") || !strings.Contains(res.Body.String(), "dataset.mount") || strings.Contains(res.Body.String(), secret) {
		t.Fatal(res.Body.String())
	}
}

func (f fileFixture) testAuditPolicy(t *testing.T) {
	event := system.ComputeEvent{Action: "idle.stop", OwnerID: 27, InstanceID: f.id, Target: fmt.Sprintf("instance/%d", f.id), Result: "success"}
	if audit.RecordSystem(event) == nil {
		t.Fatal("missing trigger was accepted")
	}
	event.Policy = "idle.v1"
	if err := audit.RecordSystem(event); err != nil {
		t.Fatal(err)
	}
	var page struct {
		List []struct {
			ActorKind, Policy, RequestID string
			ActorID                      uint
		}
	}
	res := f.call("GET", "/hostSystem/audit?account=27&action=idle.stop", f.admin, "", nil, nil)
	expectFileResponse(t, res, 0, &page)
	if len(page.List) != 1 || page.List[0].ActorID != 0 || page.List[0].ActorKind != "system" || page.List[0].Policy != "idle.v1" || page.List[0].RequestID == "" {
		t.Fatal(res.Body.String())
	}
}
