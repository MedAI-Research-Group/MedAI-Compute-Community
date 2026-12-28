package integration

import (
	"fmt"
	"strings"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/google/uuid"
)

func TestAdminPersonalInstances(t *testing.T) {
	f := newFileFixture(t)
	owner, token := f.tokenFor(t, system.MedAIAdminAuthority)
	var account system.SysUser
	if err := f.db.First(&account, owner).Error; err != nil {
		t.Fatal(err)
	}
	inst := model.Instance{UserId: ptr(int64(owner)), ContainerStatus: ptr("exited")}
	if err := f.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query string
		total int
	}{
		{"&mine=true", 1},
		{"&mine=true&userId=0", 0},
		{"", 2},
	} {
		var page struct {
			Total int
			List  []model.Instance
		}
		path := "/instance/getInstanceList?page=1&pageSize=1" + tc.query
		expectFileResponse(t, f.call("GET", path, token, "", nil, nil), 0, &page)
		if page.Total != tc.total || len(page.List) != min(tc.total, 1) || tc.total == 1 && page.List[0].ID != inst.ID {
			t.Fatalf("unexpected page for %s: %+v", tc.query, page)
		}
	}
	run := model.TrainingRun{OwnerID: owner, OwnerUUID: account.UUID.String(), Run: uuid.NewString(), InstanceID: inst.ID}
	if err := f.db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	var archive []model.TrainingRun
	expectFileResponse(t, f.call("GET", "/instance/training?archive=1", token, "", nil, nil), 0, &archive)
	if len(archive) != 1 || archive[0].Run != run.Run {
		t.Fatal("missing personal experiment")
	}
	expectFileResponse(t, f.call("GET", "/instance/training?archive=1", f.admin, "", nil, nil), 0, &archive)
	if len(archive) != 0 {
		t.Fatal("administrator can see another account's personal experiment")
	}
	path := fmt.Sprintf("/instance/training?ID=%d", inst.ID)
	var preview struct{ Blocked string }
	expectFileResponse(t, f.call("GET", path+"&preview=1", token, "", nil, nil), 0, &preview)
	if !strings.Contains(preview.Blocked, "启动") {
		t.Fatal("expected stopped instance diagnostic", preview)
	}
	expectFileResponse(t, f.call("GET", path, f.admin, "", nil, nil), 7, nil)
	expectFileResponse(t, f.call("GET", path+"&preview=1", f.admin, "", nil, nil), 7, nil)
	expectFileResponse(t, f.json("POST", "/instance/training", f.admin, map[string]any{
		"ID": inst.ID, "op": "plan", "run": run.Run, "action": "stop",
	}), 7, nil)
	for _, tool := range []string{"jupyter", "tensorboard"} {
		// An invalid body reaches the tool handler only with both Casbin and role access.
		msg := expectFileResponse(t, f.json("POST", "/instance/"+tool, token, map[string]any{}), 7, nil)
		if msg != "请求无效" {
			t.Fatalf("admin cannot reach %s: %s", tool, msg)
		}
	}
}
