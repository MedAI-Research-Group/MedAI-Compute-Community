package instance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/audit"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// Serialize the sampler, session transitions, policy edits and confirmations in
// the single Tianqi process. No Docker calls while holding this lock.
var activityMu sync.Mutex
var sessions = map[uint]int{}
var terminals = map[uint]int{}

type IdleReport struct {
	model.Activity
	HasGPU       bool       `json:"hasGPU"`
	GPUIdle      bool       `json:"gpuIdle"`
	Release      bool       `json:"release"`
	Name         string     `json:"name"`
	Sessions     int        `json:"sessions"`
	StopAt       *time.Time `json:"stopAt"`
	LastSSHLogin *time.Time `json:"lastSSHLogin"`
}

func idlePolicy(db *gorm.DB) (model.IdlePolicy, error) {
	var p model.IdlePolicy
	r := db.Limit(1).Find(&p)
	if r.RowsAffected == 0 {
		p = model.IdlePolicy{ID: 1, WindowMinutes: 5, IdleMinutes: 25, GraceMinutes: 30, ExemptIDs: []uint{}}
	}
	return p, r.Error
}

func SetIdlePolicy(ctx context.Context, p model.IdlePolicy) error {
	if p.AutoStop && p.AutoRelease || p.WindowMinutes < 1 || p.WindowMinutes > 43200 || p.IdleMinutes < 1 || p.IdleMinutes > 43200 || p.GraceMinutes < 1 || p.GraceMinutes > 43200 || p.ExemptIDs == nil {
		return errors.New("invalid policy")
	}
	activityMu.Lock()
	defer activityMu.Unlock()
	p.ID = 1
	return global.GVA_DB.WithContext(ctx).Transaction(func(db *gorm.DB) error {
		old, err := idlePolicy(db)
		if err != nil {
			return err
		}
		if err = db.Save(&p).Error; err != nil {
			return err
		}
		q := db.Model(&model.Activity{})
		if old.AutoRelease == p.AutoRelease && old.AutoStop == p.AutoStop && old.WindowMinutes == p.WindowMinutes && old.IdleMinutes == p.IdleMinutes && old.GraceMinutes == p.GraceMinutes {
			q = q.Where("instance_id IN ?", append(old.ExemptIDs, p.ExemptIDs...))
		} else {
			q = q.Where("instance_id > 0")
		}
		return q.Updates(map[string]any{"round": "", "quiet_since": nil, "notified_at": nil, "reason": "策略已更新，重新观察"}).Error
	})
}

func activityFor(db *gorm.DB, inst model.Instance) (model.Activity, error) {
	var a model.Activity
	err := db.Where("instance_id = ?", inst.ID).Find(&a).Error
	owner := uint(value(inst.UserId))
	if a.InstanceID == 0 || a.OwnerID != owner || a.ContainerID != value(inst.ContainerId) {
		a = model.Activity{InstanceID: inst.ID, OwnerID: owner, ContainerID: value(inst.ContainerId)}
	}
	return a, err
}

func clearRound(a *model.Activity, reason string) {
	a.QuietSince = nil
	a.Delivered = false
	a.Round = ""
	a.NotifiedAt = nil
	a.Reason = reason
}

// ReviewIdle applies a fresh, server-collected observation to a specific
// reminder. It never stops the instance or grants a lease to do so.
func ReviewIdle(ctx context.Context, target model.Instance, round string, sample model.ActivitySample) (IdleReport, error) {
	activityMu.Lock()
	defer activityMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	var inst model.Instance
	if round == "" || target.ID == 0 || db.First(&inst, target.ID).Error != nil ||
		value(inst.ContainerId) != value(target.ContainerId) || value(inst.UserId) != value(target.UserId) || value(inst.NodeId) != value(target.NodeId) {
		return IdleReport{}, errors.New("invalid review target")
	}
	if err := recordActivity(ctx, inst, sample); err != nil {
		return IdleReport{}, err
	}
	report, err := currentReport(db, inst, sample.At)
	if report.Round != round {
		clearRound(&report.Activity, "提醒已失效或活动已恢复")
	}
	return report, err
}

func RecordActivity(ctx context.Context, inst model.Instance, s model.ActivitySample) error {
	activityMu.Lock()
	defer activityMu.Unlock()
	return recordActivity(ctx, inst, s)
}

// Include bursts between snapshots. A backwards counter invalidates the reading.
func includeIntervalCPU(prev model.ActivitySample, s *model.ActivitySample) {
	if s.CPUTime == nil || prev.CPUTime == nil || s.Run != prev.Run {
		return
	}
	if *s.CPUTime < *prev.CPUTime || !s.At.After(prev.At) {
		s.CPU = nil
		return
	}
	avg := 100 * float64(*s.CPUTime-*prev.CPUTime) / float64(s.At.Sub(prev.At))
	if s.CPU != nil && avg > *s.CPU {
		s.CPU = &avg
	}
}

func recordActivity(ctx context.Context, inst model.Instance, s model.ActivitySample) error {
	db := global.GVA_DB.WithContext(ctx)
	var notice model.Activity
	var message string
	err := db.Transaction(func(db *gorm.DB) error {
		p, err := idlePolicy(db)
		if err != nil {
			return err
		}
		a, err := activityFor(db, inst)
		if err != nil {
			return err
		}
		s.Sessions = sessions[inst.ID]
		// Waiting registrations and unverified training runs need protection even
		// before a process appears in Docker top.
		var jobs int64
		if err := db.Model(&model.TrainingRun{}).Where("instance_id = ? AND finished_at IS NULL", inst.ID).Count(&jobs).Error; err != nil {
			return err
		}
		if jobs > 0 {
			busy := true
			s.Tasks = &busy
		}
		var prev model.ActivitySample
		if n := len(a.History); n > 0 {
			prev = a.History[n-1]
		}
		if !s.At.After(prev.At) {
			return errors.New("out of order activity")
		}
		includeIntervalCPU(prev, &s)
		a.History = append(a.History, s)
		if n := len(a.History); n > 120 {
			a.History = a.History[n-120:]
		}
		if s.At.Sub(prev.At) > maxGap || s.Run != prev.Run || s.GPUState != prev.GPUState {
			clearRound(&a, "采样中断或实例重启")
		}
		gpuKnown := s.GPUState == "none" || (s.GPUState == "available" && s.GPU != nil && *s.GPU == 0 && s.GPUMemory != nil && *s.GPUMemory == 0)
		active := s.Sessions > 0 || value(s.Tasks) || value(s.CPU) >= 1 || value(s.GPU) > 0 || value(s.GPUMemory) > 0 || (prev.IO != nil && s.IO != nil && *prev.IO != *s.IO && prev.Run == s.Run)
		switch {
		case active:
			a.LastUsed = &s.At
			clearRound(&a, "检测到会话、任务、读写或资源使用")
		case slices.Contains(p.ExemptIDs, inst.ID):
			clearRound(&a, "已豁免")
		case value(inst.ContainerStatus) != "running" || a.OwnerID == 0 || a.ContainerID == "" || s.Run == "" || s.CPU == nil || *s.CPU < 0 || s.Tasks == nil || s.IO == nil || !gpuKnown:
			clearRound(&a, "状态或采样不完整")
		default:
			if a.QuietSince == nil {
				a.QuietSince = &s.At
			}
			a.Reason = "持续观察中"
			if s.At.Sub(*a.QuietSince) >= time.Duration(p.WindowMinutes+p.IdleMinutes)*time.Minute {
				a.Reason = fmt.Sprintf("观察 %d 分钟后持续 %d 分钟 CPU 低于单核 1%%，未发现会话、任务、读写、GPU 使用或显存占用", p.WindowMinutes, p.IdleMinutes)
				if a.Round == "" {
					a.Delivered = false
					a.Round = uuid.NewString()
					a.NotifiedAt = &s.At
					event := system.ComputeEvent{RequestID: a.Round, Policy: "idle.reminder", InstanceID: inst.ID, OwnerID: a.OwnerID, Target: fmt.Sprintf("instance/%d", inst.ID), Action: "idle.notify", Result: "success", Reason: "continuous_low_usage"}
					if err := audit.RecordSystemTx(db, event); err != nil {
						return err
					}
				}
			}
		}
		if a.Round != "" && !a.Delivered {
			notice = a
			action := "仅提醒，请确认继续使用或主动释放"
			if p.AutoStop || p.AutoRelease && s.GPUState == "available" {
				target := "归还 GPU 并切回无卡"
				if p.AutoStop {
					target = "停止整台实例"
				}
				action = fmt.Sprintf("预计 %s 复核后%s，可确认继续使用", planTime(s.At.Add(time.Duration(p.GraceMinutes)*time.Minute)), target)
			}
			message = fmt.Sprintf("实例 #%d 持续闲置，%s", inst.ID, action)
		}
		return db.Save(&a).Error
	})
	if err != nil || notice.Round == "" {
		return err
	}
	if err := Notify(ctx, notice.OwnerID, "idle", notice.Round, message); err != nil {
		return err
	}
	return db.Model(&model.Activity{}).Where("instance_id = ? AND round = ?", inst.ID, notice.Round).Updates(map[string]any{"delivered": true, "notified_at": s.At}).Error
}

func currentReport(db *gorm.DB, inst model.Instance, now time.Time) (IdleReport, error) {
	a, err := activityFor(db, inst)
	r := IdleReport{Activity: a, Name: value(inst.Name), Sessions: sessions[inst.ID]}
	if n := len(a.History); n > 0 {
		last := a.History[n-1]
		r.HasGPU = last.GPUState == "available"
		r.GPUIdle = r.HasGPU && last.GPU != nil && last.GPUMemory != nil && *last.GPU == 0 && *last.GPUMemory == 0
		if r.GPUIdle && a.QuietSince == nil {
			r.Reason = "GPU 空闲，整机仍受保护 · " + r.Reason
		}
	}
	if a.Round != "" && !a.Delivered {
		clearRound(&r.Activity, "站内提醒待送达")
	} else if value(inst.ContainerStatus) != "running" {
		clearRound(&r.Activity, "实例未运行或状态未知")
	} else if r.Sessions > 0 {
		clearRound(&r.Activity, "会话中")
	} else if n := len(a.History); n == 0 || now.Sub(a.History[n-1].At) > maxGap || now.Before(a.History[n-1].At) {
		clearRound(&r.Activity, "缺少近期采样")
	}
	return r, err
}

func IdleReports(ctx context.Context, owner uint, now time.Time) (model.IdlePolicy, []IdleReport, error) {
	activityMu.Lock()
	defer activityMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	p, err := idlePolicy(db)
	if err != nil {
		return p, nil, err
	}
	q := db.Model(&model.Instance{})
	if owner != 0 {
		q = q.Where("user_id = ?", owner)
	}
	var instances []model.Instance
	if err = q.Find(&instances).Error; err != nil {
		return p, nil, err
	}
	rows := []IdleReport{}
	for _, inst := range instances {
		r, err := currentReport(db, inst, now)
		if err != nil {
			return p, nil, err
		}
		if slices.Contains(p.ExemptIDs, inst.ID) {
			clearRound(&r.Activity, "已豁免")
		}
		r.Release = p.AutoRelease && r.HasGPU
		if (p.AutoStop || r.Release) && r.Round != "" && r.NotifiedAt != nil {
			deadline := r.NotifiedAt.Add(time.Duration(p.GraceMinutes) * time.Minute)
			r.StopAt = &deadline
		}
		if owner != 0 {
			if r.Round == "" {
				continue
			}
			r.History = nil
		}
		rows = append(rows, r)
	}
	return p, rows, nil
}

var ErrRenewalDenied = errors.New("已有同节点候补或本次运行续用次数已达上限，请归还 GPU。实际任务仍受保护")

func ConfirmIdle(ctx context.Context, id, owner uint, round string, now time.Time) error {
	activityMu.Lock()
	defer activityMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	var inst model.Instance
	if id == 0 || owner == 0 || round == "" || db.Where("user_id = ?", owner).First(&inst, id).Error != nil {
		return errors.New("invalid notice")
	}
	r, err := currentReport(db, inst, now)
	if err != nil || r.Round != round {
		return errors.New("invalid notice")
	}
	if r.HasGPU {
		run := r.History[len(r.History)-1].Run
		policy, err := queuePolicy(db)
		if err != nil {
			return err
		}
		if run != r.RenewedRun {
			r.Renewals = 0
		}
		if run == "" || r.Renewals >= *policy.MaxRenewals {
			return ErrRenewalDenied
		}
		var waiting int64
		if err := db.Model(&model.GPURequest{}).Where("node_id = ? AND owner_id <> ? AND status IN (?, ?) AND (starts_at IS NULL OR starts_at <= ?) AND (ends_at IS NULL OR ends_at > ?)", value(inst.NodeId), owner, "queued", "booked", now, now).Count(&waiting).Error; err != nil {
			return err
		}
		if waiting > 0 {
			return ErrRenewalDenied
		}
		r.RenewedRun = run
		r.Renewals++
	}
	clearRound(&r.Activity, "已确认继续使用")
	return db.Save(&r.Activity).Error
}

// OpenActivitySession counts authenticated connections, including sessions
// which start and finish between two Docker samples.
func OpenActivitySession(id uint) func() {
	return openSession(id, false)
}

func openSession(id uint, terminal bool) func() {
	activityMu.Lock()
	sessions[id]++
	if terminal {
		terminals[id]++
	}
	activityMu.Unlock()
	markUsed(id)
	return func() {
		activityMu.Lock()
		defer activityMu.Unlock()
		sessions[id]--
		if terminal {
			terminals[id]--
			if terminals[id] == 0 {
				delete(terminals, id)
			}
		}
		if sessions[id] == 0 {
			delete(sessions, id)
		}
	}
}

// SSH forwarding can outlive the shell. Count login once and track active channels separately.
func MarkSSHLogin(id uint) { markUsed(id) }

func markUsed(id uint) {
	activityMu.Lock()
	defer activityMu.Unlock()
	db := global.GVA_DB
	var inst model.Instance
	if id == 0 || db == nil || db.First(&inst, id).Error != nil {
		return
	}
	a, err := activityFor(db, inst)
	if err == nil {
		now := time.Now()
		a.LastUsed = &now
		clearRound(&a, "会话或工作目录访问")
		err = db.Save(&a).Error
	}
	if err != nil {
		global.GVA_LOG.Warn("记录实例活动失败", zap.Uint("instance", id), zap.Error(err))
	}
}
