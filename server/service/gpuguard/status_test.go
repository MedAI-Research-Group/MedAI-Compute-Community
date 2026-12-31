package gpuguard

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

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
