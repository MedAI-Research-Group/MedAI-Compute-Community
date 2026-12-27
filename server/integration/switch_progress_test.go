package integration

import (
	"fmt"
	"strings"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"gorm.io/gorm"
)

func TestSwitchProgressScopedToActiveConfirmation(t *testing.T) {
	f := newContentionFixture(t, 2)
	f.free(t, 1)
	owner, peer := f.members[0], f.members[1]
	body := map[string]any{"instanceId": owner.id, "gpus": 1, "action": "preview"}
	var preview struct{ Token string }
	expectFileResponse(t, f.json("POST", "/instance/switchSpec", owner.token, body), 0, &preview)
	if preview.Token == "" {
		t.Fatal("missing preview token")
	}

	const route = "/instance/switchProgress"
	path := fmt.Sprintf("%s?ID=%d", route, owner.id)
	poll := func(actor, url, token string, active bool) {
		t.Helper()
		rec := f.call("GET", url, actor, "", nil, map[string]string{"X-Switch-Token": token})
		var data map[string]any
		expectFileResponse(t, rec, 0, &data)
		if rec.Header().Get("Cache-Control") != "no-store" || strings.Contains(rec.Body.String(), preview.Token) {
			t.Fatal("cacheable progress or leaked switch token")
		}
		if active {
			if stage, _ := data["stage"].(string); stage == "" {
				t.Fatal("missing active switch stage")
			}
		} else if len(data) != 0 {
			t.Fatal("unexpected switch progress")
		}
	}
	poll(owner.token, path, preview.Token, false)

	// Poll during the first instance lookup while confirmation holds provisionMu.
	// The fixture lacks verified storage, so confirmation will then fail safely.
	checked := false
	if err := f.db.Callback().Query().Before("gorm:query").Register("test:poll_switch", func(db *gorm.DB) {
		if _, ok := db.Statement.Dest.(*model.Instance); !ok || checked {
			return
		}
		checked = true
		poll(owner.token, path, preview.Token, true)
		poll(peer.token, path, preview.Token, false)
		poll(f.admin, path, preview.Token, false)
		poll(owner.token, fmt.Sprintf("%s?ID=%d", route, peer.id), preview.Token, false)
		poll(owner.token, path, "invalid", false)
		poll(owner.token, path+"&token="+preview.Token, "", false)
	}); err != nil {
		t.Fatal(err)
	}
	body["action"], body["token"] = "confirm", preview.Token
	expectFileResponse(t, f.json("POST", "/instance/switchSpec", owner.token, body), 7, nil)
	if !checked {
		t.Fatal("confirmation did not reach instance lookup")
	}
	poll(owner.token, path, preview.Token, false)
	var count int64
	if err := f.db.Model(&system.SysOperationRecord{}).Where("path = ?", "/api"+route).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("progress polls wrote %d audit records, err=%v", count, err)
	}
	_, legacy := f.tokenFor(t, system.MedAILegacyAuthority)
	expectFileResponse(t, f.call("GET", path, legacy, "", nil, nil), 7, nil)
}
