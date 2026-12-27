package instance

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestNoticeDelivery(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(err)
	sqlDB, err := db.DB()
	must(err)
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()
	old := global.GVA_DB
	global.GVA_DB = db
	defer func() { global.GVA_DB = old }()
	must(db.AutoMigrate(&model.Notice{}, &model.NoticeBinding{}, &model.NoticeChannel{}, &system.SysUser{}))
	u := system.SysUser{UUID: uuid.New(), Enable: 1, AuthorityId: 888}
	must(db.Create(&u).Error)
	claims := &request.CustomClaims{BaseClaims: request.BaseClaims{ID: u.ID, UUID: u.UUID, AuthorityId: 888}}
	ctx := context.Background()
	t.Setenv("MEDAI_FEISHU_APP_ID", "cli_test")
	t.Setenv("MEDAI_FEISHU_APP_SECRET", "private")
	t.Setenv("MEDAI_COMPUTE_URL", "https://compute.test/")
	var sends []string
	fail := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/authen/v2/oauth/token":
			io.WriteString(w, `{"code":0,"access_token":"user"}`)
		case "/authen/v1/user_info":
			io.WriteString(w, `{"code":0,"data":{"open_id":"ou_test"}}`)
		case "/auth/v3/tenant_access_token/internal":
			io.WriteString(w, `{"code":0,"tenant_access_token":"bot"}`)
		case "/im/v1/messages":
			var m map[string]string
			json.NewDecoder(r.Body).Decode(&m)
			if strings.Contains(m["content"], "private") || m["receive_id"] != "ou_test" || m["uuid"] == "" {
				t.Error("unsafe payload", m)
			}
			sends = append(sends, m["uuid"])
			if fail {
				http.Error(w, "private", 503)
				return
			}
			io.WriteString(w, `{"code":0,"data":{"message_id":"ok"}}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	f := noticeClient{base: srv.URL, client: srv.Client()}
	change := func(input NoticeInput) error { _, err := f.change(ctx, claims, input); return err }
	must(change(NoticeInput{Action: "channel", Enabled: true}))
	start, err := f.change(ctx, claims, NoticeInput{Action: "start"})
	must(err)
	target, err := url.Parse(start)
	must(err)
	if target.Query().Get("code_challenge") == "" {
		t.Fatal("missing PKCE challenge")
	}
	bind := NoticeInput{Action: "bind", State: target.Query().Get("state"), Code: "test"}
	must(change(bind))
	if change(bind) == nil {
		t.Fatal("replayed OAuth state")
	}
	must(change(NoticeInput{Action: "subscribe", Kinds: []string{"training"}}))
	queue := func(key string) { must(Notify(ctx, u.ID, "training", key, "private command")) }
	queue("private")
	queue("private")
	must(Notify(ctx, u.ID, "idle", "private", "private"))
	must(f.deliver(ctx))
	var rows []model.Notice
	must(db.Order("id").Find(&rows).Error)
	if len(rows) != 2 || len(sends) != 1 || rows[0].Status != "retry" || rows[1].Status != "local" {
		t.Fatal(rows, sends)
	}
	due := func() {
		must(db.Model(&model.Notice{}).Where("status = ?", "retry").Update("next_at", time.Now().Add(-time.Second)).Error)
	}
	fail = false
	due()
	must(f.deliver(ctx))
	must(f.deliver(ctx))
	if len(sends) != 2 || sends[0] != sends[1] {
		t.Fatal(sends)
	}
	fail = true
	other := &request.CustomClaims{BaseClaims: request.BaseClaims{ID: u.ID + 1, UUID: uuid.New(), AuthorityId: 9002, ComputeRole: "member", SessionVersion: 1}}
	if _, err := f.change(ctx, other, NoticeInput{Action: "channel", Enabled: false}); err == nil {
		t.Fatal("member configured channel")
	}
	must(Notify(ctx, u.ID+1, "training", "private", "other user's message"))
	inbox, err := ListNotices(ctx, other, 0)
	must(err)
	if len(inbox.Rows) != 1 || inbox.Rows[0].Message != "other user's message" || len(inbox.Audit) != 0 {
		t.Fatal("inbox privacy", inbox)
	}
	inbox, err = ListNotices(ctx, claims, 0)
	must(err)
	audit, err := json.Marshal(inbox.Audit)
	must(err)
	if len(inbox.Rows) != 2 || len(inbox.Audit) != 1 || strings.Contains(string(audit), "private") {
		t.Fatal("unsafe audit", string(audit))
	}
	timeout := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(80 * time.Millisecond) }))
	defer timeout.Close()
	timed := noticeClient{base: timeout.URL, client: &http.Client{Timeout: 10 * time.Millisecond}}
	queue("timeout")
	for i := 0; i < 4; i++ {
		must(timed.deliver(ctx))
		due()
	}
	var failed model.Notice
	must(db.Where("status = ?", "failed").First(&failed).Error)
	if failed.Attempts != 3 || failed.NextAt != nil {
		t.Fatal(failed)
	}
	queue("unsubscribe")
	must(change(NoticeInput{Action: "subscribe"}))
	must(change(NoticeInput{Action: "subscribe", Kinds: []string{"training"}}))
	must(f.deliver(ctx))
	if len(sends) != 2 {
		t.Fatal("resubscribing revived cancelled notice")
	}
	queue("revoked")
	must(db.Model(&u).Update("enable", 2).Error)
	must(f.deliver(ctx))
	must(db.Model(&u).Update("enable", 1).Error)
	if len(sends) != 2 {
		t.Fatal("sent after revocation")
	}
	start, err = f.change(ctx, claims, NoticeInput{Action: "start"})
	must(err)
	target, err = url.Parse(start)
	must(err)
	bind.State = target.Query().Get("state")
	must(change(bind))
	must(change(NoticeInput{Action: "subscribe", Kinds: []string{"training"}}))
	queue("second")
	must(f.deliver(ctx))
	due()
	must(change(NoticeInput{Action: "unbind"}))
	must(f.deliver(ctx))
	if len(sends) != 3 {
		t.Fatal("sent after unlink")
	}
	start, err = f.change(ctx, claims, NoticeInput{Action: "start"})
	must(err)
	target, err = url.Parse(start)
	must(err)
	bind.State = target.Query().Get("state")
	must(change(bind))
	must(change(NoticeInput{Action: "subscribe", Kinds: []string{"training"}}))
	queue("during-token-fetch")
	interrupted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/v3/tenant_access_token/internal" {
			t.Error("message sent after consent withdrawn")
			return
		}
		if err := change(NoticeInput{Action: "unbind"}); err != nil {
			t.Error(err)
		}
		io.WriteString(w, `{"code":0,"tenant_access_token":"bot"}`)
	}))
	defer interrupted.Close()
	worker := noticeClient{base: interrupted.URL, client: interrupted.Client()}
	must(worker.deliver(ctx))
	var latest model.Notice
	must(db.Last(&latest).Error)
	if latest.Status != "cancelled" {
		t.Fatal(latest)
	}
}
