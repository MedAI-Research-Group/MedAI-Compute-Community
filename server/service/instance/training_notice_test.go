package instance

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestTrainingNoticeRetry(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{NowFunc: func() time.Time { return now }})
	must(err)
	sqlDB, err := db.DB()
	must(err)
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()
	old, client := global.GVA_DB, feishuClient
	global.GVA_DB = db
	defer func() { global.GVA_DB, feishuClient = old, client }()
	must(db.AutoMigrate(&model.Notice{}, &model.NoticeBinding{}, &model.NoticeChannel{}, &system.SysUser{}, &model.TrainingRun{}, &model.Instance{}))
	user := system.SysUser{UUID: uuid.New(), Enable: 1, AuthorityId: system.MedAIMemberAuthority, ExternalSub: ptr("member1"), ComputeRole: "member", PulseRole: "member", SessionVersion: 1}
	must(db.Create(&user).Error)
	owner := int64(user.ID)
	inst := model.Instance{UserId: &owner}
	must(db.Create(&inst).Error)
	must(db.Create(&model.NoticeBinding{OwnerID: user.ID, AccountUUID: user.UUID, AuthorityID: user.AuthorityId, ComputeRole: "member", SessionVersion: 1, AppID: "app", Revision: "rev", OpenID: ptr("fake"), Kinds: "training"}).Error)
	must(db.Create(&model.NoticeChannel{ID: 1, AppID: "app", Revision: "channel", Enabled: true}).Error)
	run := model.TrainingRun{ID: 73, Run: uuid.NewString(), InstanceID: inst.ID, OwnerID: user.ID, OwnerUUID: user.UUID.String(), SessionVersion: 1, Notification: "feishu", Action: "cpu", Status: "success", Result: "private", Experiment: "private", FinishedAt: &now}
	must(db.Create(&run).Error)
	var keys []string
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/status":
			io.WriteString(w, `{"sub":"member1","compute_role":"member","session_version":1}`)
		case "/auth/v3/tenant_access_token/internal":
			io.WriteString(w, `{"code":0,"tenant_access_token":"fake"}`)
		case "/im/v1/messages":
			var msg map[string]string
			if json.NewDecoder(r.Body).Decode(&msg) != nil || msg["uuid"] == "" || msg["receive_id"] != "fake" || !strings.Contains(msg["content"], "训练 #73 成功") || !strings.Contains(msg["content"], "https://compute.test/#/layout/instance?training=73") || strings.Contains(msg["content"], "private") || strings.Contains(msg["content"], run.Run) {
				t.Error("unexpected training payload", msg)
			}
			keys = append(keys, msg["uuid"])
			http.Error(w, "private", 503)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer receiver.Close()
	feishuClient = noticeClient{base: receiver.URL, client: receiver.Client()}
	t.Setenv("MEDAI_FEISHU_APP_ID", "app")
	t.Setenv("MEDAI_FEISHU_APP_SECRET", "fake")
	t.Setenv("MEDAI_COMPUTE_URL", "https://compute.test")
	t.Setenv("MEDAI_PULSE_SSO_VERIFY_URL", receiver.URL+"/verify")
	t.Setenv("MEDAI_PULSE_SSO_SECRET", strings.Repeat("x", 32))
	for i, want := range []string{"retry", "retry", "failed", "failed"} {
		must(ReconcileTraining(ctx))
		must(DeliverNotices(ctx))
		result, err := TrainingResult(ctx, user.ID, run.ID)
		must(err)
		if result.Status != "success" || result.Delivery != want || result.Attempts != min(i+1, 3) {
			t.Fatal(result)
		}
		now = now.Add(3 * time.Minute)
	}
	claims := &request.CustomClaims{BaseClaims: request.BaseClaims{ID: user.ID, UUID: user.UUID, AuthorityId: user.AuthorityId, ComputeRole: "member", SessionVersion: 1}}
	inbox, err := ListNotices(ctx, claims, 0)
	must(err)
	if len(inbox.Rows) != 1 || strings.Contains(inbox.Rows[0].Message, "private") || inbox.Rows[0].TrainingID != run.ID || len(keys) != 3 || keys[0] != keys[1] || keys[1] != keys[2] {
		t.Fatal(inbox, keys)
	}
}
