package instance_test

import (
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	api "github.com/flipped-aurora/gin-vue-admin/server/api/v1/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/middleware"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestGPUAuditHTTP(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := gorm.Open(sqlite.Open(":memory:"))
	check(err)
	check(db.AutoMigrate(&system.SysOperationRecord{}, &system.SysUser{}, &model.Instance{}, &model.GPURequest{}, &model.QueueCommand{}, &model.GPUQueuePolicy{}, &model.GPUGrant{}, &model.GPUGrantEvent{}, &model.GPUGrantReviewer{}, &model.GPUReportGrant{}))
	old := global.GVA_DB
	global.GVA_DB = db
	t.Cleanup(func() { global.GVA_DB = old })
	for i, role := range []uint{system.MedAIAdminAuthority, system.MedAIMemberAuthority, system.MedAIMemberAuthority} {
		u := system.SysUser{AuthorityId: role, Enable: 1}
		u.ID = uint(i + 1)
		if role == system.MedAIMemberAuthority {
			sub := strconv.Itoa(i)
			u.ExternalSub, u.ComputeRole, u.SessionVersion = &sub, "member", 1
		}
		check(db.Create(&u).Error)
	}
	owner := int64(2)
	inst := model.Instance{UserId: &owner}
	inst.ID = 42
	check(db.Create(&inst).Error)
	check(db.Create(&model.GPURequest{ID: 7, OwnerID: 2, InstanceID: 42, Version: 1, Status: "queued"}).Error)
	check(db.Create(&model.GPUGrant{ID: 8, OwnerID: 2, InstanceID: 42, Status: "pending"}).Error)

	r := gin.New()
	var claims request.CustomClaims
	r.Use(middleware.ComputeAudit, func(c *gin.Context) { c.Set("claims", &claims) })
	h := &api.InstanceApi{}
	r.POST("/instance/jupyter", h.Jupyter)
	r.POST("/instance/tensorboard", h.TensorBoard)
	for path, handle := range map[string]gin.HandlerFunc{"gpuInventory": h.GPUInventory, "gpuQueue": h.GPUQueue, "gpuGrant": h.GPUGrant, "training": h.Training, "switchSpec": h.SwitchSpec, "shutdownPlan": h.ShutdownPlan, "gpuUsage": h.GPUUsage} {
		r.POST("/instance/"+path, handle)
	}
	for i, tc := range []struct {
		path, body, action, target, result string
		actor, owner, instance             uint
	}{
		{"gpuInventory", `{"nodeId":3,"uuid":"GPU-12345678-aaaa-aaaa-aaaa-123456789abc","reason":"secret-marker","action":"release"}`, "gpu.control", "gpu/3/5ba4bb001380f53527f5c62f", "denied", 2, 0, 0},
		{"gpuQueue?ID=99", `{"action":"cancel","id":7,"version":1,"requestId":"secret-marker","instanceId":99}`, "queue.change", "queue/7", "success", 1, 2, 42},
		{"gpuQueue?ID=99", `{"action":"policy","requestId":"secret-marker-policy","id":7,"policy":{"fairHours":24,"starveMinutes":10,"maxCards":2}}`, "queue.change", "queue/policy", "success", 1, 0, 0},
		{"gpuGrant?ID=99", `{"action":"grantReviewer","teacherId":3,"memberId":2}`, "grant.change", "grant/reviewer/3", "success", 1, 2, 0},
		{"gpuGrant?ID=99", `{"action":"reject","id":8,"reason":"secret-marker","instanceId":99}`, "grant.change", "grant/8", "success", 1, 2, 42},
		{"training?ID=99", `{"id":42,"run":"secret-marker","action":"invalid"}`, "training.change", "instance/42", "failure", 2, 2, 42},
		{"switchSpec?ID=99", `{"instanceId":42,"gpus":1,"action":"confirm","token":"secret-marker"}`, "spec.switch", "instance/42", "failure", 1, 2, 42},
		{"switchSpec", `{"instanceId":42,"gpus":1,"action":"confirm","token":"secret-marker"}`, "spec.switch", "instance/42", "failure", 1, 2, 42},
		{"switchSpec", `{"instanceId":42,"gpus":1,"action":"confirm","token":"secret-marker","force":true}`, "spec.force_switch", "instance/42", "failure", 1, 2, 42},
		{"shutdownPlan?ID=42", `{"runKey":"secret-marker","ID":99}`, "shutdown.change", "instance/42", "failure", 3, 2, 42},
		{"gpuUsage?ID=99", `{"ownerId":2,"viewerId":3,"grant":true}`, "gpu.report.grant", "viewer/3", "success", 1, 2, 0},
		{"gpuUsage?ID=99", `{"ownerId":2,"viewerId":3,"grant":false}`, "gpu.report.revoke", "viewer/3", "success", 1, 2, 0},
		{"gpuUsage?ID=99", `{"ownerId":2,"viewerId":3,"grant":true}`, "report.authorize", "/instance/gpuUsage", "denied", 2, 0, 0},
		{"training?ID=99", `{"id":42,"unknown":"secret-marker"}`, "training.change", "/instance/training", "failure", 2, 0, 0},
		{"tensorboard?ID=99", `{"ID":42,"run":"secret-marker","op":"open","directory":"/data/../secret-marker"}`, "tensorboard.change", "instance/42", "failure", 2, 2, 42},
		{"tensorboard", `{"ID":42,"op":"open","port":6006}`, "tensorboard.change", "/instance/tensorboard", "failure", 2, 0, 0},
		{"jupyter?ID=99", `{"ID":42,"op":"open","directory":"/data/../secret-marker"}`, "jupyter.change", "instance/42", "failure", 2, 2, 42},
		{"jupyter", `{"ID":42,"op":"open","port":8888}`, "jupyter.change", "/instance/jupyter", "failure", 2, 0, 0},
	} {
		claims.BaseClaims = request.BaseClaims{ID: tc.actor, AuthorityId: system.MedAIMemberAuthority, ComputeRole: "member", SessionVersion: 1}
		if tc.actor == 1 {
			claims.AuthorityId = system.MedAIAdminAuthority
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/instance/"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Request-ID", "secret-marker")
		r.ServeHTTP(w, req)
		var rows []system.SysOperationRecord
		check(db.Order("id").Find(&rows).Error)
		if len(rows) != i+1 {
			t.Fatalf("%s: %d rows after %d requests", tc.path, len(rows), i+1)
		}
		e := rows[i]
		raw, err := json.Marshal(e)
		check(err)
		if e.RequestID == "" || e.RequestID != w.Header().Get("X-Request-ID") || e.ActorID != tc.actor || e.OwnerID != tc.owner || e.InstanceID != tc.instance || e.Target != tc.target || e.Action != tc.action || e.Result != tc.result || strings.Contains(string(raw), "secret-marker") {
			t.Fatalf("%s: response %s, event %+v", tc.path, w.Body.String(), e.ComputeEvent)
		}
	}
}
