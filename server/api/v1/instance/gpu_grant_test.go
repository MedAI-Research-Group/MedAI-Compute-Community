package instance_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	api "github.com/flipped-aurora/gin-vue-admin/server/api/v1/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestGPUGrantHTTP(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.AutoMigrate(&model.GPUGrantReviewer{}, &model.GPUReportGrant{}, &model.GPUAllocation{}, &model.GPURequest{}, &model.ComputeQuota{}, &computenode.ComputeNode{}, &model.GPUGrant{}, &model.GPUGrantEvent{}, &system.SysUser{}, &model.Instance{}); err != nil {
		t.Fatal(err)
	}
	old := global.GVA_DB
	global.GVA_DB = db
	t.Cleanup(func() { global.GVA_DB = old })
	for i, role := range []uint{9002, 9002, 888, 9002} {
		u := system.SysUser{AuthorityId: role}
		if role == 9002 {
			sub := fmt.Sprint(i)
			u.ExternalSub = &sub
			u.ComputeRole = "member"
			u.SessionVersion = 1
		}
		if err = db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
	}
	var report service.GrantReport
	call := func(actor uint, payload any, code int) []model.GPUGrant {
		t.Helper()
		role := uint(9002)
		if actor == 3 {
			role = 888
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		method := "POST"
		if payload == nil {
			method = "GET"
		}
		b, _ := json.Marshal(payload)
		c.Request = httptest.NewRequest(method, "/instance/gpuGrant", bytes.NewReader(b))
		c.Set("claims", &request.CustomClaims{BaseClaims: request.BaseClaims{ID: actor, AuthorityId: role, ComputeRole: "member", SessionVersion: 1}})
		(&api.InstanceApi{}).GPUGrant(c)
		var resp struct {
			Code int
			Data service.GrantReport
		}
		if json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Code != code {
			t.Fatal(w.Body.String())
		}
		report = resp.Data
		return resp.Data.Rows
	}
	now := time.Now().UTC()
	body := map[string]any{"action": "submit", "name": "trial", "purpose": "evaluation", "gpu": 2, "cpu": 24, "memoryGiB": 48, "startsAt": now, "endsAt": now.Add(time.Hour), "status": "approved"}
	call(1, body, 7)
	delete(body, "status")
	call(1, body, 0)
	rows := call(1, nil, 0)
	if len(rows) != 1 || rows[0].Status != "pending" || len(call(2, nil, 0)) != 0 {
		t.Fatal(rows)
	}
	decision := map[string]any{"action": "approve", "id": rows[0].ID, "reason": "ok"}
	call(2, decision, 7)
	call(3, decision, 0)
	call(3, decision, 7)
	if call(1, nil, 0)[0].Status != "approved" {
		t.Fatal("missing approval")
	}

	if err = db.Create(&model.GPUReportGrant{ViewerID: 2, OwnerID: 4}).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint{1, 2, 4} {
		call(id, body, 0)
		if err = db.Create(&model.GPUAllocation{OwnerID: id, StartedAt: now.Add(-time.Hour), ReleasedAt: &now}).Error; err != nil {
			t.Fatal(err)
		}
	}
	review := func(id uint, action string, code int) {
		call(2, map[string]any{"action": action, "id": id, "reason": "review"}, code)
	}
	review(4, "approve", 7)
	permission := map[string]any{"action": "grantReviewer", "teacherId": 2, "memberId": 2}
	call(3, permission, 7)
	permission["memberId"] = 1
	call(2, permission, 7)
	call(3, permission, 0)
	if len(call(2, nil, 0)) != 3 || len(report.Accounts) != 1 || report.Accounts[0].OwnerID != 1 || len(report.Hours) != 1 || report.Hours[1] != 1 || report.Defaults != nil || len(report.Reviewers) != 0 {
		t.Fatalf("unexpected reviewer scope: %+v", report)
	}
	for _, row := range report.Rows {
		if row.OwnerID == 4 {
			t.Fatal("report permission leaked applicant")
		}
	}
	review(3, "approve", 7)
	review(4, "reject", 7)
	review(1, "revoke", 0)
	review(2, "approve", 0)
	review(2, "approve", 7)
	permission["action"] = "revokeReviewer"
	call(2, permission, 7)
	call(3, permission, 0)
	review(2, "revoke", 7)
	if len(call(2, nil, 0)) != 1 || len(report.Accounts)+len(report.Hours)+len(report.Events) != 0 {
		t.Fatal("revoked reviewer retained access")
	}
}
