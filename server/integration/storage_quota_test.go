package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
)

func (f fileFixture) testStorageQuota(t *testing.T) {
	t.Cleanup(func() {
		if err := f.db.Where("kind = ?", "workspace").Delete(&model.StorageLimit{}).Error; err != nil {
			t.Error(err)
		}
	})
	t.Setenv("MEDAI_PROJECT_QUOTA", "")
	t.Setenv("EVAL_DATASETS_ROOT", t.TempDir())
	const route = "/instance/storageQuota"
	id, member := f.tokenFor(t, system.MedAILegacyAuthority)
	set := func(token string, owner uint, limit any, code int) {
		expectFileResponse(t, f.json("PUT", route, token, map[string]any{"kind": "workspace", "ownerId": owner, "limitGiB": limit}), code, nil)
	}
	set(member, id, 4, 7)
	set(f.admin, 0, 5, 0)
	set(f.admin, id, 2, 0)
	check := func(limit int, override bool) {
		var report struct {
			Accounts []struct {
				OwnerID   uint
				Workspace struct {
					LimitGiB           int
					Override, Enforced bool
					Reason             string
				}
			}
		}
		expectFileResponse(t, f.call("GET", route, member, "", nil, nil), 0, &report)
		if len(report.Accounts) != 1 || report.Accounts[0].OwnerID != id {
			t.Fatalf("account scope: %+v", report)
		}
		w := report.Accounts[0].Workspace
		if w.LimitGiB != limit || w.Override != override || w.Enforced || w.Reason == "" {
			t.Fatalf("quota: %+v", w)
		}
	}
	check(2, true)
	set(f.admin, id, nil, 0)
	check(5, false)
	login := f.memberLogin(t)
	ownerID, owner := login(1)
	msg := expectFileResponse(t, f.json("POST", datasetScopeFiles("mkdir", "private", ""), owner, map[string]string{"path": "new"}), 7, nil)
	if !strings.Contains(msg, "硬配额") {
		t.Fatal(msg)
	}
	p := filepath.Join(os.Getenv("EVAL_DATASETS_ROOT"), collectionDirectory, "private", fmt.Sprint(ownerID), "old")
	if err := os.WriteFile(p, []byte("retained"), 0600); err != nil {
		t.Fatal(err)
	}
	var usage struct {
		Accounts []struct {
			Private struct {
				UsedBytes uint64
				Enforced  bool
			}
		}
	}
	expectFileResponse(t, f.call("GET", route, owner, "", nil, nil), 0, &usage)
	if len(usage.Accounts) != 1 || usage.Accounts[0].Private.UsedBytes == 0 || usage.Accounts[0].Private.Enforced {
		t.Fatalf("unmetered: %+v", usage)
	}
	expectFileResponse(t, f.json("DELETE", datasetScopeFiles("delete", "private", ""), owner, map[string]string{"path": "old"}), 0, nil)
	var audit struct {
		List []struct {
			OwnerID        uint
			Target, Reason string
		}
	}
	expectFileResponse(t, f.call("GET", "/hostSystem/audit?action=quota.update&result=success", f.admin, "", nil, nil), 0, &audit)
	if len(audit.List) < 3 || audit.List[0].OwnerID != id || !strings.Contains(audit.List[0].Target, "workspace") {
		t.Fatalf("quota audit: %+v", audit)
	}
	expectFileResponse(t, f.call("GET", "/hostSystem/audit?action=file.mkdir&result=denied", f.admin, "", nil, nil), 0, &audit)
	if len(audit.List) == 0 || audit.List[0].Reason != "storage_quota_unavailable" {
		t.Fatalf("quota denial: %+v", audit)
	}

}
