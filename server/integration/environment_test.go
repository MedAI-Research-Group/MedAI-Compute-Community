package integration

import (
	"fmt"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/google/uuid"
)

func (f fileFixture) testEnvironment(t *testing.T) {
	owner, token := f.memberLogin(t)(1)
	const snapshots = "/instance/snapshots"
	var list []any
	expectFileResponse(t, f.call("GET", snapshots, token, "", nil, nil), 0, &list)
	row := instance.Instance{Name: ptr("source"), UserId: ptr(int64(owner))}
	if err := f.db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	res := f.call("POST", fmt.Sprintf("%s?ID=%d", snapshots, row.ID), token, "", nil, nil)
	if msg := expectFileResponse(t, res, 7, nil); !strings.Contains(msg, "配额") {
		t.Fatal(msg)
	}
	check := func(request, action string) {
		var events struct {
			List []struct {
				Action, Result string
				OwnerID        uint
			}
		}
		expectFileResponse(t, f.call("GET", "/hostSystem/audit?requestId="+request, f.admin, "", nil, nil), 0, &events)
		if len(events.List) != 1 || events.List[0].Action != action || events.List[0].Result == "success" || events.List[0].OwnerID != owner {
			t.Fatalf("unexpected audit %+v", events)
		}
	}
	check(res.Header().Get("X-Request-ID"), "snapshot.save")
	missing := f.json("POST", "/instance/createInstance", token, map[string]any{"name": "restore", "snapshotId": uuid.NewString(), "nodeId": 1, "imageId": 1})
	if msg := expectFileResponse(t, missing, 7, nil); !strings.Contains(msg, "请求标识") {
		t.Fatal(msg)
	}
	check(missing.Header().Get("X-Request-ID"), "snapshot.restore")
	restore := f.json("POST", "/instance/createInstance", token, map[string]any{"creationRequestId": uuid.NewString(), "name": "restore", "snapshotId": uuid.NewString(), "nodeId": 1, "imageId": 1})
	if msg := expectFileResponse(t, restore, 7, nil); !strings.Contains(msg, "快照") {
		t.Fatal(msg)
	}
	check(restore.Header().Get("X-Request-ID"), "snapshot.restore")
	if len(list) != 0 {
		t.Fatal("unexpected snapshot")
	}
	for _, endpoint := range []string{snapshots, "/instance/dependencies"} {
		res := f.call("POST", fmt.Sprintf("%s?ID=%d", endpoint, f.id), token, "", nil, nil)
		if msg := expectFileResponse(t, res, 7, nil); msg != "没有权限" {
			t.Fatal(msg)
		}
	}
}
