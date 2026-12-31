package gpuguard

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestBlockersMatchActiveAndQuietTime(t *testing.T) {
	v := newVisits()
	v.enter(7, "管理", "GET", "/system/hostMetrics")
	v.enter(7, "管理", "POST", "/hostSystem/gpuMaintenance")
	finish := v.enter(8, "成员甲", "GET", "/instance/terminal")
	v.enter(8, "成员甲", "GET", "/instance/idle")()
	rows, control := v.blockers(7, time.Now())
	if !control || len(rows) != 1 || !rows[0].Active || rows[0].Action != "网页终端" || rows[0].Name != "成员甲" {
		t.Fatalf("unexpected blockers: %+v", rows)
	}
	finish()
	done := v.recent[8].at
	rows, _ = v.blockers(7, done.Add(33*time.Second))
	if len(rows) != 1 || rows[0].Remaining != 12 || rows[0].Active {
		t.Fatalf("wrong countdown: %+v", rows)
	}
	rows, _ = v.blockers(7, done.Add(quietTime))
	if len(rows) != 0 {
		t.Fatal("stale visit")
	}
	v.enter(7, "管理", "POST", "/hostSystem/gpuMaintenance")
	rows, _ = v.blockers(7, time.Now())
	if len(rows) != 1 || !rows[0].Self {
		t.Fatal("concurrent admin operation not shown")
	}
}

func TestReminderOnlyForCurrentVisitor(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.Notice{}); err != nil {
		t.Fatal(err)
	}
	original := activity
	activity = newVisits()
	defer func() { activity = original; delete(reminders.sent, 8) }()
	Enter(8, "成员甲", "GET", "/system/hostMetrics")()
	if Remind(db, 7, 7) == nil || Remind(db, 7, 9) == nil {
		t.Fatal("invalid recipient")
	}
	if err := Remind(db, 7, 8); err != nil {
		t.Fatal(err)
	}
	if Reminder(8) == "" || Reminder(7) != "" || !Visitors(7)[0].Reminded || Remind(db, 7, 8) == nil {
		t.Fatal("reminder isolation or throttle")
	}
	var notices []model.Notice
	if err := db.Find(&notices).Error; err != nil || len(notices) != 1 || notices[0].OwnerID != 8 || notices[0].Kind != "maintenance" || notices[0].Status != "local" {
		t.Fatalf("unexpected notices: %+v %v", notices, err)
	}
}

func TestImmediateRebootRequiresLiveRequest(t *testing.T) {
	now := time.Now()
	v := newVisits()
	v.probe, v.actor, v.until = "now:test", 7, now.Add(25*time.Second)
	v.enter(7, "管理", "POST", "/hostSystem/gpuMaintenance")
	v.enter(7, "管理", "GET", "/system/hostMetrics")
	v.recent[7] = visit{user: 7, at: now}
	if v.idle("idle", now) || !v.idle(v.probe, now) || v.idle("now:other", now) || v.idle(v.probe, v.until) {
		t.Fatal("invalid manual probe checks")
	}
	v.recent[8] = visit{user: 8, at: now}
	if v.idle(v.probe, now) {
		t.Fatal("another user is active")
	}
	v.recent[8] = visit{user: 8, at: now.Add(-time.Minute)}
	if !v.idle(v.probe, now) {
		t.Fatal("old visit blocked reboot")
	}
	finish := v.enter(8, "成员", "GET", "/system/hostMetrics")
	if v.idle(v.probe, now) {
		t.Fatal("another request is active")
	}
	finish()
	delete(v.recent, 8)
	v.enter(7, "管理", "PUT", "/instance/transfers")
	if v.idle(v.probe, now) {
		t.Fatal("active upload")
	}
	if RestartNow(context.Background(), 0, "确认重启") == nil || RestartNow(context.Background(), 7, "") == nil || Request("restartNow") == nil {
		t.Fatal("reboot without confirmation")
	}
}

func TestGuardRejectsStaleAndRedactsMembers(t *testing.T) {
	now := time.Unix(1000, 0)
	for _, bad := range []string{"", "{}", `{"at":909,"state":"mismatch"}`, `{"at":1001,"state":"unknown"}`, `{"at":1000,"state":"healthy","count":4,"expected":5,"driver":"a","library":"a"}`, `{"at":1000,"state":"healthy","count":5,"expected":5,"driver":"a","library":"b"}`} {
		if decode([]byte(bad), now, true).State != "offline" {
			t.Fatal(bad)
		}
	}
	sample := []byte(`{"at":999,"state":"mismatch","driver":"a","library":"b","blocker":"busy","history":[{"message":"admin"}],"activeContainers":[{"id":"internal-id","engine":"platform","status":"running"}]}`)
	if s := decode(sample, now, false); s.Driver != "" || s.Library != "" || s.History != nil || s.Blocker != "" || s.State != "mismatch" || len(s.Active) != 0 {
		t.Fatal(s)
	}
	if s := decode(sample, now, true); s.Driver != "a" || len(s.History) != 1 || len(s.Active) != 1 {
		t.Fatal(s)
	} else if data, err := json.Marshal(s); err != nil || strings.Contains(string(data), "internal-id") {
		t.Fatal("internal identifiers must not be serialized")
	}
	if Request("reboot") == nil {
		t.Fatal("direct reboot allowed")
	}
}
