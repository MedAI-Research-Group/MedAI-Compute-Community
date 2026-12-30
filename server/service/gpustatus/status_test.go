package gpustatus

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/service/hostmetrics"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestDashboardGPU(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := gorm.Open(sqlite.Open(":memory:"))
	check(err)
	check(db.AutoMigrate(&model.GPUAllocation{}, &model.GPUReading{}, &system.SysUser{}))
	groups := map[string]string{}
	member := func(name, group string) system.SysUser {
		sub := "sub-" + name
		u := system.SysUser{UUID: uuid.New(), ExternalSub: &sub, NickName: name, ComputeRole: "member", AuthorityId: system.MedAIMemberAuthority, SessionVersion: 3}
		check(db.Create(&u).Error)
		groups[sub] = group
		return u
	}
	owner, peer, other := member("张三", "1"), member("李四", "1"), member("王五", "2")
	now := time.Now().UTC().Truncate(time.Second)
	a := model.GPUAllocation{InstanceID: 10, NodeID: 1, OwnerID: owner.ID, OwnerSubject: *owner.ExternalSub, WorkspaceID: "1", Device: "uuid-a", StartedAt: now.Add(-time.Hour)}
	check(db.Create(&a).Error)
	snap := Snapshot{At: now, NodeID: 1, Devices: map[string]Device{
		"uuid-a": {State: "allocated", InstanceID: 10}, "uuid-b": {State: "available"}, "uuid-c": {State: "reserved"}, "uuid-d": {State: "isolated"}, "uuid-e": {State: "external"},
		"uuid-f": {State: "checking"}, "uuid-g": {State: "failed"},
	}}
	view := func(u system.SysUser) map[string]Status {
		t.Helper()
		claims := &request.CustomClaims{BaseClaims: request.BaseClaims{ID: u.ID, AuthorityId: u.AuthorityId, UUID: u.UUID, SessionVersion: u.SessionVersion, ComputeRole: u.ComputeRole}}
		result, err := snap.View(db, claims, now, func(_ context.Context, sub string, version uint64) string {
			if version != 3 {
				t.Fatal("unexpected session")
			}
			return groups[sub]
		})
		check(err)
		return result
	}
	admin := system.SysUser{UUID: uuid.New(), AuthorityId: system.MedAIAdminAuthority, NickName: "管理员"}
	check(db.Create(&admin).Error)
	got := view(peer)
	snap.Devices["hold"] = Device{State: "reserved", HostAccount: "ddf", HostReason: "等待优先使用", HostUntil: now.Add(120 * time.Minute)}
	if h := view(admin)["hold"]; h.HostAccount != "ddf" {
		t.Fatal("lost host operator", h)
	}
	if h := view(peer)["hold"]; h.HostAccount != "" || h.HostSeconds == nil || *h.HostSeconds != 7200 || h.HostReason != "等待优先使用" || h.IdleCandidate != "" {
		t.Fatal("lost host hold", h)
	}
	delete(snap.Devices, "hold")
	if got["uuid-f"].State != "checking" || got["uuid-g"].State != "failed" {
		t.Fatal("lost probe status", got)
	}
	snap.Devices["waiting"] = Device{State: "unverified", RequestsPaused: true, CanVerify: true, ControlKey: "verify-key"}
	if status := view(peer)["waiting"]; status.CanVerify || status.ControlKey != "" {
		t.Fatal("member received verification controls", status)
	}
	zeroSample, used := 0, 1
	sample := hostmetrics.GPU{UUID: "waiting", UtilizationPercent: &zeroSample, MemoryUsedMiB: &zeroSample}
	states := view(admin)
	if status := ByIndex([]hostmetrics.GPU{sample}, states)[0]; !status.CanVerify || !status.RequestsPaused || status.State != "unavailable" {
		t.Fatal("paused GPU awaiting verification must allow administrator verification", status)
	}
	sample.MemoryUsedMiB = &used
	if ByIndex([]hostmetrics.GPU{sample}, states)[0].CanVerify {
		t.Fatal("newer activity must hide verification")
	}
	delete(snap.Devices, "waiting")
	b, err := json.Marshal(got["uuid-a"])
	check(err)
	if string(b) != `{"state":"occupied","owner":"张三","seconds":3600}` || got["uuid-b"].State != "free" || got["uuid-c"].State != "reserved" || got["uuid-d"].State != "unavailable" || got["uuid-e"].State != "external" {
		t.Fatalf("unexpected projection: %s %+v", b, got)
	}
	if masked := view(other)["uuid-a"]; masked.Owner != "" || masked.Seconds != nil {
		t.Fatal("other group can see owner")
	}
	stale := peer
	stale.SessionVersion++
	if view(stale)["uuid-a"].Owner != "" {
		t.Fatal("stale session can see owner")
	}
	stale.ComputeRole = ""
	if view(stale) != nil {
		t.Fatal("legacy viewer has access")
	}
	if view(admin)["uuid-a"].Owner != owner.NickName {
		t.Fatal("admin lost owner")
	}

	zero := 0.0
	var readings []model.GPUReading
	for i := 0; i <= 60; i++ {
		readings = append(readings, model.GPUReading{AllocationID: a.ID, At: now.Add(-time.Duration(i) * 30 * time.Second), Run: "run", Utilization: &zero, Memory: &zero})
	}
	check(db.Create(&readings).Error)
	check(snap.MeasureIdle(db))
	if view(peer)["uuid-a"].State != "idle" {
		t.Fatal("missing idle state")
	}
	snap.Devices["uuid-a"] = Device{State: "allocated", InstanceID: 10, Requestable: true, RequestsPaused: true, ControlKey: "device-key"}
	if got := view(peer)["uuid-a"]; !got.RequestsPaused || got.ControlKey != "" || got.ControlNode != 0 || got.IdleCandidate != "" || got.IdleWait != nil || got.Owner != owner.NickName || got.IdleSeconds == nil {
		t.Fatal("paused allocation must remain visible without application or management controls", got)
	}
	if got := view(admin)["uuid-a"]; got.ControlKey != "device-key" || got.ControlNode != 1 || got.IdleCandidate != "" || !got.RequestsPaused {
		t.Fatal("admin must be able to resume a paused allocation", got)
	}
	snap.Devices["uuid-a"] = Device{State: "allocated", InstanceID: 10, Requestable: true, NeedsVerification: true}
	candidate := view(peer)["uuid-a"]
	if candidate.IdleSeconds == nil || *candidate.IdleSeconds != 1800 || candidate.IdleWait != nil || view(other)["uuid-a"].IdleSeconds != nil {
		t.Fatal("idle duration missing or disclosed outside the workspace", candidate)
	}
	if candidate.IdleHint != "验证已过期，可先申请，归还后自动复验" || view(other)["uuid-a"].IdleHint != "" {
		t.Fatal("verification notice must be scoped to eligible peers")
	}
	if candidate.IdleCandidate == "" || candidate.NodeID != 1 || view(owner)["uuid-a"].IdleCandidate != "" || view(other)["uuid-a"].IdleCandidate != "" {
		t.Fatal("idle application must be scoped to a different member of the same workspace")
	}
	if got := view(admin)["uuid-a"]; got.IdleCandidate != candidate.IdleCandidate || got.NodeID != 1 || got.IdleHint != candidate.IdleHint {
		t.Fatal("administrator cannot apply through the same idle card", got)
	}
	staleAdmin := admin
	staleAdmin.SessionVersion++
	if view(staleAdmin)["uuid-a"].IdleCandidate != "" {
		t.Fatal("stale administrator can apply")
	}
	own := a
	own.ID, own.OwnerID, own.OwnerSubject, own.Device = 0, admin.ID, "", "uuid-admin"
	check(db.Create(&own).Error)
	snap.Devices[own.Device] = Device{State: "allocated", InstanceID: own.InstanceID, Requestable: true}
	snap.idle[own.ID] = "run"
	if got := view(admin)[own.Device]; got.IdleCandidate != "" || got.IdleHint != "你已占用这张卡，可在实例管理中归还" {
		t.Fatal("administrator may not request their own GPU", got)
	}
	busy, zeroInt := 1, 0
	changed := ByIndex([]hostmetrics.GPU{{UUID: "uuid-a", UtilizationPercent: &busy, MemoryUsedMiB: &zeroInt}}, view(peer))[0]
	if changed.IdleCandidate != "" || changed.IdleHint != "" || changed.State != "occupied" || changed.IdleSeconds != nil || changed.IdleWait != nil {
		t.Fatal("new telemetry must revoke the idle application", changed)
	}
	snap.PrivatePools = map[uint]bool{peer.ID: true}
	if view(peer)["uuid-a"].IdleCandidate != "" {
		t.Fatal("contributor must not apply for a public card")
	}
	snap.PrivatePools = nil
	t.Run("idle contribution", func(t *testing.T) {
		original := snap.Devices[a.Device]
		defer func() {
			snap.Devices[a.Device] = original
			snap.PrivatePools = nil
		}()
		loan := Device{State: "allocated", InstanceID: a.InstanceID, Contributed: true, Requestable: true}
		snap.Devices[a.Device] = loan
		now = now.Add(-30 * time.Second)
		snap.At = now
		check(snap.MeasureIdle(db))
		if got := view(peer)[a.Device]; got.IdleCandidate != "" || got.IdleWait == nil || *got.IdleWait != 30 {
			t.Fatal("borrowed GPU must wait for the full idle window", got)
		}
		now = now.Add(30 * time.Second)
		snap.At = now
		check(snap.MeasureIdle(db))
		if got := view(peer)[a.Device]; !got.Contributed || got.IdleCandidate != candidate.IdleCandidate || got.NodeID != snap.NodeID {
			t.Fatal("same-group member cannot request a borrowed GPU after 30 minutes", got)
		}
		for _, u := range []system.SysUser{owner, other, admin} {
			if got := view(u)[a.Device]; got.IdleCandidate != "" || got.NodeID != 0 || got.IdleWait != nil {
				t.Fatal("self, another group or unverified admin can request a loan", got)
			}
		}
		groupAdmin := member("组内管理员", "1")
		groupAdmin.AuthorityId = system.MedAIAdminAuthority
		groupAdmin.ComputeRole = "admin"
		check(db.Save(&groupAdmin).Error)
		if view(groupAdmin)[a.Device].IdleCandidate == "" {
			t.Fatal("verified group administrator cannot request a loan")
		}
		delete(groups, *groupAdmin.ExternalSub)
		if view(groupAdmin)[a.Device].IdleCandidate != "" {
			t.Fatal("lost workspace membership still authorizes a loan")
		}
		for _, id := range []uint{owner.ID, peer.ID} {
			snap.PrivatePools = map[uint]bool{id: true}
			if view(peer)[a.Device].IdleCandidate != "" {
				t.Fatal("contributor's own allocation or private pool was bypassed")
			}
		}
		snap.PrivatePools = nil
		for _, state := range []string{"external", "reserved", "unknown"} {
			loan.State = state
			snap.Devices[a.Device] = loan
			if got := view(peer)[a.Device]; got.IdleCandidate != "" || got.IdleWait != nil {
				t.Fatal("non-platform allocation exposed for idle return", got)
			}
		}
		loan.State, loan.HostReason = "allocated", "等待优先使用"
		snap.Devices[a.Device] = loan
		if got := view(peer)[a.Device]; got.IdleCandidate != "" || got.State == "idle" {
			t.Fatal("host hold bypassed", got)
		}
	})
	for _, test := range []struct {
		field string
		value any
	}{
		{"utilization", 1.0}, {"memory", 0.01}, {"memory", nil}, {"run", "another-run"},
	} {
		row := readings[10]
		check(db.Model(&model.GPUReading{}).Where("allocation_id = ? AND at = ?", row.AllocationID, row.At).Update(test.field, test.value).Error)
		check(snap.MeasureIdle(db))
		if view(peer)["uuid-a"].State != "occupied" {
			t.Fatal("observation did not restart", test)
		}
		check(db.Save(&readings[10]).Error)
	}
	snap.At = now.Add(56 * time.Second)
	check(snap.MeasureIdle(db))
	if snap.IdleRun(a.ID) != "" {
		t.Fatal("stale reading counted as idle")
	}
	snap.At = now
	for _, shift := range []time.Duration{25 * time.Second, 26 * time.Second} {
		moved := readings[10]
		check(db.Delete(&moved).Error)
		moved.At = moved.At.Add(shift)
		check(db.Create(&moved).Error)
		check(snap.MeasureIdle(db))
		if (snap.IdleRun(a.ID) != "") != (shift == 25*time.Second) {
			t.Fatal("wrong 55-second sampling boundary", shift)
		}
		check(db.Delete(&moved).Error)
		check(db.Create(&readings[10]).Error)
	}
	check(db.Delete(&readings[10]).Error)
	check(snap.MeasureIdle(db))
	short := view(peer)["uuid-a"]
	if short.IdleSeconds == nil || *short.IdleSeconds != 270 || short.IdleWait == nil || *short.IdleWait != 1530 || short.IdleCandidate != "" || view(owner)["uuid-a"].IdleWait != nil {
		t.Fatal("incorrect countdown after an interruption", short)
	}
	if view(peer)["uuid-a"].State != "occupied" {
		t.Fatal("sampling gap counted as idle")
	}
	groups[*owner.ExternalSub] = "2"
	if view(peer)["uuid-a"].Owner != "" || view(other)["uuid-a"].Owner != "" {
		t.Fatal("workspace changed during allocation")
	}
	check(db.Model(&a).Update("workspace_id", "").Error)
	if view(other)["uuid-a"].Owner != owner.NickName || view(peer)["uuid-a"].Owner != "" {
		t.Fatal("unscoped live allocation must use verified current membership")
	}
	delete(groups, *owner.ExternalSub)
	if view(other)["uuid-a"].Owner != "" {
		t.Fatal("offline owner identity disclosed")
	}
	check(db.Model(&a).Update("released_at", now).Error)
	if s := view(peer)["uuid-a"]; s.State != "unknown" || s.Owner != "" || s.Seconds != nil {
		t.Fatalf("stale assignment: %+v", s)
	}
	snap.At = now.Add(-time.Minute)
	if view(peer) != nil {
		t.Fatal("stale inventory")
	}
}

func TestDashboardDurationHistory(t *testing.T) {
	now := time.Now().UTC()
	start := now.Add(-2 * time.Hour)
	prev := Snapshot{NodeID: 1, At: now.Add(-30 * time.Second), Devices: map[string]Device{"a": {State: "available", ObservedSince: start}}, quiet: map[uint]quietPeriod{1: {start, now.Add(-time.Minute), "run", false}}}
	next := Snapshot{NodeID: 1, At: now, Devices: map[string]Device{"a": {State: "available"}}, quiet: map[uint]quietPeriod{1: {now.Add(-31 * time.Minute), now, "run", true}}}
	next.TrackDurations(&prev)
	if next.Devices["a"].ObservedSince != start || next.quiet[1].start != start || next.IdleRun(1) != "" {
		t.Fatal("display continuity must not grant admission")
	}
	next.At = now.Add(time.Minute)
	next.TrackDurations(&prev)
	if next.Devices["a"].ObservedSince != next.At {
		t.Fatal("stale free observation reused")
	}
}

func TestStatusFollowsDeviceAcrossReordering(t *testing.T) {
	zero, busy := 0, 10
	states := map[string]Status{
		"a": {State: "idle", Owner: "张三"},
		"b": {State: "free"},
		"c": {State: "free"},
	}
	got := ByIndex([]hostmetrics.GPU{
		{Index: 0, UUID: "b", MemoryUsedMiB: &zero, UtilizationPercent: &zero},
		{Index: 1, UUID: "a", MemoryUsedMiB: &busy, UtilizationPercent: &zero},
		{Index: 2, UUID: "c", MemoryUsedMiB: &zero},
		{Index: 3},
	}, states)
	if len(got) != 3 || got[0].State != "free" || got[0].Owner != "" || got[1].Owner != "张三" || got[1].State != "occupied" || got[2].State != "unknown" {
		t.Fatalf("unexpected device projection: %+v", got)
	}
}

func TestDashboardTransition(t *testing.T) {
	now := time.Now().UTC()
	viewer := &request.CustomClaims{BaseClaims: request.BaseClaims{ID: 1, AuthorityId: system.MedAIAdminAuthority}}
	s := &Snapshot{At: now, NodeID: 1, Updating: true, Switching: []string{"old", "new"},
		Devices: map[string]Device{
			"old":     {State: "allocated", InstanceID: 2},
			"new":     {State: "available"},
			"other":   {State: "allocated", InstanceID: 3, Requestable: true},
			"spare":   {State: "available"},
			"held":    {State: "reserved"},
			"unknown": {State: "unknown"},
		}}
	// This path must work without waiting for the ledger or identity service.
	view := func(age time.Duration) map[string]Status {
		t.Helper()
		out, err := s.DashboardView(nil, viewer, now.Add(age), nil)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, age := range []time.Duration{time.Second, 71 * time.Second} {
		got := view(age)
		if got["old"] != (Status{State: "switching"}) || got["new"] != (Status{State: "switching"}) ||
			got["other"] != (Status{State: "updating", Previous: "occupied"}) ||
			got["spare"] != (Status{State: "updating", Previous: "free"}) ||
			got["held"] != (Status{State: "updating", Previous: "reserved"}) || len(got) != 5 {
			t.Fatal(got)
		}
		zero, busy := 0, 80
		indexed := ByIndex([]hostmetrics.GPU{
			{Index: 0, UUID: "spare", MemoryUsedMiB: &busy, UtilizationPercent: &zero},
			{Index: 3, UUID: "new"}, {Index: 4, UUID: "other-device"},
		}, got)
		if len(indexed) != 2 || indexed[0].Previous != "" || indexed[3].State != "switching" {
			t.Fatal(indexed)
		}
	}
	if got := view(dashboardHistory + time.Second); len(got) != 2 || got["new"].State != "switching" {
		t.Fatal("stale history", got)
	}
	viewer.AuthorityId = 0
	if view(time.Second) != nil {
		t.Fatal("unauthorized viewer")
	}
	viewer.AuthorityId = system.MedAIAdminAuthority
	s.Updating, s.Switching = false, nil
	if got := view(71 * time.Second); got["new"].Previous != "free" || got["old"].State != "updating" {
		t.Fatal("missed refresh", got)
	}
	if len(view(dashboardHistory+time.Second)) != 0 || view(-time.Second) != nil {
		t.Fatal("invalid time window")
	}
}
