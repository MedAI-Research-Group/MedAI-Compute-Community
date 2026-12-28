package instance

import (
	"context"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestLatestToolRunOwnership(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	old := global.GVA_DB
	global.GVA_DB = db
	defer func() { global.GVA_DB = old }()
	if err := db.AutoMigrate(&model.Instance{}, &system.SysUser{}, &model.TrainingRun{}); err != nil {
		t.Fatal(err)
	}
	add := func(v any) {
		if err := db.Create(v).Error; err != nil {
			t.Fatal(err)
		}
	}
	user := system.SysUser{UUID: uuid.New(), Enable: 1, AuthorityId: system.MedAIMemberAuthority, ExternalSub: ptr("member1"), ComputeRole: "member", SessionVersion: 1}
	add(&user)
	owner, node, dir := int64(user.ID), int64(2), uint(3)
	inst := model.Instance{UserId: &owner, NodeId: &node, WorkDirectoryID: &dir}
	add(&inst)
	ctx := context.Background()
	if _, _, err := latestToolRun(ctx, user.ID, inst.ID); err == nil {
		t.Fatal("missing batch")
	}
	for _, r := range []model.TrainingRun{
		{Run: "first", OwnerID: user.ID, OwnerSubject: "member1", DirectoryID: 3, NodeID: 2},
		{Run: "second", OwnerID: user.ID, OwnerSubject: "member1", DirectoryID: 3, NodeID: 2},
		{Run: "other-user", OwnerID: user.ID + 1, OwnerSubject: "member2", DirectoryID: 3, NodeID: 2},
		{Run: "old-account", OwnerID: user.ID, OwnerSubject: "member2", DirectoryID: 3, NodeID: 2},
		{Run: "other-dir", OwnerID: user.ID, OwnerSubject: "member1", DirectoryID: 4, NodeID: 2},
		{Run: "other-node", OwnerID: user.ID, OwnerSubject: "member1", DirectoryID: 3, NodeID: 1},
	} {
		r.InstanceID = inst.ID
		add(&r)
	}
	run, path, err := latestToolRun(ctx, user.ID, inst.ID)
	if err != nil || run != "second" || path != "/data/medai-second.events" {
		t.Fatal(run, path, err)
	}
	if _, _, err := latestToolRun(ctx, user.ID+1, inst.ID); err == nil {
		t.Fatal("foreign access")
	}
	admin := system.SysUser{UUID: uuid.New(), Enable: 1, AuthorityId: system.MedAIAdminAuthority}
	add(&admin)
	if _, _, err := latestToolRun(ctx, admin.ID, inst.ID); err == nil {
		t.Fatal("administrator accessed a member's TensorBoard")
	}
	adminID, adminDir := int64(admin.ID), uint(4)
	own := model.Instance{UserId: &adminID, NodeId: &node, WorkDirectoryID: &adminDir}
	add(&own)
	batch := model.TrainingRun{Run: "admin-batch", OwnerID: admin.ID, OwnerUUID: admin.UUID.String(), InstanceID: own.ID, DirectoryID: 4, NodeID: 2}
	add(&batch)
	if run, _, err := latestToolRun(ctx, admin.ID, own.ID); err != nil || run != batch.Run {
		t.Fatal("missing admin batch", run, err)
	}
	if !trainingOwnerActive(ctx, db, &batch) || !currentTrainingGrant(ctx, db, &batch) {
		t.Fatal("local administrator cannot run personal training")
	}
	if err := db.Model(&admin).Update("session_version", 1).Error; err != nil {
		t.Fatal(err)
	}
	if trainingOwnerActive(ctx, db, &batch) || currentTrainingGrant(ctx, db, &batch) {
		t.Fatal("stale administrator grant accepted")
	}
}

func TestSeparateToolOrigins(t *testing.T) {
	for _, tc := range []struct {
		domain, console      string
		httpsOnly, optIn, ok bool
	}{
		{"tools.example.net", "https://compute.example.org", true, false, true},
		{"tools.example.org", "https://compute.example.org", true, true, false},
		{"tools.example.net", "http://192.0.2.5", false, true, true},
		{"tools.example.net", "http://192.0.2.5", false, false, false},
		{"tools.example.net", "http://192.0.2.5", true, true, false},
		{"tools.example.net", "http://192.0.2.5/path", false, true, false},
		{"tools.example.net", "http://compute.example.net", false, true, false},
		{"192.0.2.5", "http://192.0.2.5", false, true, false},
		{"tools.example.net", "https://compute.example.org", false, true, false},
	} {
		g, err := configuredGateway(tc.domain, tc.console, tc.httpsOnly, tc.optIn)
		if (err == nil && g != nil) != tc.ok {
			t.Errorf("unexpected gateway for %+v: %v", tc, err)
		}
	}
}
