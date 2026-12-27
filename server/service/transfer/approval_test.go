package transfer

import (
	"context"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func setup(t *testing.T) context.Context {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(t.TempDir()+"/jobs.db"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.AutoMigrate(&Record{}, &Grant{}, &system.SysUser{}); err != nil {
		t.Fatal(err)
	}
	old := global.GVA_DB
	global.GVA_DB = db
	t.Cleanup(func() { global.GVA_DB = old; s, _ := db.DB(); s.Close() })
	u := system.SysUser{Username: "member", Enable: 1}
	u.ID = 12
	if err = db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	return t.Context()
}

func sample() Request {
	return Request{Action: "submit", Kind: "dataset", Name: "MRI", Version: "1", Reason: "validation", Confirmed: true, Source: "local", Files: []File{{Path: "scan", Size: 3, SHA256: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}}}
}
func TestApprovalBeforeBytes(t *testing.T) {
	ctx := setup(t)
	r := sample()
	r.OwnerID = 99
	r.Files[0].Received = 3
	j, err := Action(ctx, 12, false, r)
	if err != nil || j.OwnerID != 12 || j.State != "pending" || j.Received != 0 || j.Files[0].Received != 0 || j.Reserved != 0 {
		t.Fatal(j, err)
	}
	if _, err = Get(ctx, 99, false, j.ID); err == nil {
		t.Fatal("foreign task visible")
	}
	deny := func() {
		t.Helper()
		if _, err = Chunk(ctx, 12, j.ID, 0, 0, []byte("abc")); err == nil {
			t.Fatal("unapproved chunk")
		}
	}
	deny()
	for _, action := range []string{"start", "finish", "approve", "retry"} {
		if _, err = Action(ctx, 12, false, Request{ID: j.ID, Action: action}); err == nil {
			t.Fatal(action)
		}
	}
	if _, err = Action(ctx, 1, true, Request{ID: j.ID, Action: "reject"}); err == nil {
		t.Fatal("empty reason")
	}
	if _, err = Action(ctx, 1, true, Request{ID: j.ID, Action: "reject", Reason: "need documentation"}); err != nil {
		t.Fatal(err)
	}
	deny()
	r.PriorID = j.ID
	next, err := Action(ctx, 12, false, r)
	if err != nil || next.ID == j.ID || next.PriorID != j.ID {
		t.Fatal(next, err)
	}
	if _, err = Action(ctx, 12, false, Request{ID: next.ID, Action: "withdraw"}); err != nil {
		t.Fatal(err)
	}
	j = next
	deny()
	list, err := List(ctx, 12, false)
	if err != nil || len(list) != 2 || len(list[0].Files) != 0 || len(list[0].Events) != 0 || list[1].Rejection != "need documentation" || list[0].State != "withdrawn" {
		t.Fatal(list, err)
	}
}

func TestListBackfillsLegacyManifestOnce(t *testing.T) {
	ctx := setup(t)
	j, err := Action(ctx, 12, false, sample())
	if err != nil {
		t.Fatal(err)
	}
	db := global.GVA_DB.Model(&Record{}).Where("id = ?", j.ID)
	if err := db.UpdateColumn("summary", nil).Error; err != nil {
		t.Fatal(err)
	}
	jobs, err := List(ctx, 12, false)
	if err != nil || len(jobs) != 1 || jobs[0].Name != "MRI" || len(jobs[0].Files) != 0 {
		t.Fatal(jobs, err)
	}
	var n int64
	if err := global.GVA_DB.Model(&Record{}).Where("id = ? AND summary IS NOT NULL", j.ID).Count(&n).Error; err != nil || n != 1 {
		t.Fatal(n, err)
	}
	detail, err := Get(ctx, 12, false, j.ID)
	if err != nil || len(detail.Files) != 1 {
		t.Fatal(detail, err)
	}
}
