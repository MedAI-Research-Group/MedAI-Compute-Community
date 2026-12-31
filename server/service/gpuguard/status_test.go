package gpuguard

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestImmediateRebootRequiresLiveRequest(t *testing.T) {
	now := time.Now()
	v := visits{active: 2, work: 1, pollers: map[uint]int{7: 1}, recent: map[uint]time.Time{7: now}, probe: "now:test", actor: 7, until: now.Add(25 * time.Second)}
	if v.idle("idle", now) || !v.idle(v.probe, now) || v.idle("now:other", now) || v.idle(v.probe, v.until) {
		t.Fatal("invalid manual probe checks")
	}
	v.recent[8] = now
	if v.idle(v.probe, now) {
		t.Fatal("another user is active")
	}
	v.recent[8] = now.Add(-time.Minute)
	if !v.idle(v.probe, now) {
		t.Fatal("old visit blocked reboot")
	}
	v.active++
	if v.idle(v.probe, now) {
		t.Fatal("another request is active")
	}
	v.work++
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
