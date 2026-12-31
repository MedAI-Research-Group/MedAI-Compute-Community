package resourceadmin

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/audit"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpuguard"
	"gorm.io/gorm"
)

// One local storage controller. Never replay a destructive confirmation.
type DuplicateScan struct {
	ID                       uint   `gorm:"primaryKey"`
	Payload                  string `gorm:"type:text"`
	Next                     time.Time
	Running, Failure, Notice string
}
type DuplicateStatus struct {
	DuplicateReport
	Next     time.Time `json:"next"`
	Running  string    `json:"running"`
	Progress int64     `json:"progress"`
	Failure  string    `json:"failure"`
	Notice   string    `json:"notice"`
}

var duplicateLock sync.Mutex
var duplicateActive bool // protected by duplicateLock, distinguishes a live request from a stale job at startup
var duplicateProgress atomic.Int64

func nextScan(now time.Time) time.Time {
	t := now.In(time.FixedZone("CST", 8*3600))
	next := time.Date(t.Year(), t.Month(), t.Day()-int(t.Weekday()), 3, 0, 0, 0, t.Location())
	if !next.After(t) {
		next = next.AddDate(0, 0, 7)
	}
	return next.UTC()
}

func loadScan(db *gorm.DB) (DuplicateScan, duplicateSnapshot, error) {
	var row DuplicateScan
	var data duplicateSnapshot
	if db.Where("id=1").Limit(1).Find(&row).Error != nil {
		return row, data, errStore
	}
	if row.ID == 0 {
		row.ID = 1
		row.Next = nextScan(time.Now())
	}
	if row.Payload != "" && json.Unmarshal([]byte(row.Payload), &data) != nil {
		return row, data, errStore
	}
	return row, data, nil
}
func Duplicates(ctx context.Context, actor uint) (DuplicateStatus, error) {
	db := global.GVA_DB.WithContext(ctx)
	if !allowed(db, actor, true) {
		return DuplicateStatus{}, ErrDenied
	}
	row, data, err := loadScan(db)
	if err != nil {
		return DuplicateStatus{}, err
	}
	return DuplicateStatus{data.Report, row.Next, row.Running, duplicateProgress.Load(), row.Failure, row.Notice}, nil
}

type DuplicateRequest struct {
	Action       string `json:"action"`
	ID           string `json:"id"`
	Confirmation string `json:"confirmation"`
	Offline      bool   `json:"offline"`
}

func QueueDuplicates(ctx context.Context, actor uint, in DuplicateRequest) error {
	if !allowed(global.GVA_DB.WithContext(ctx), actor, true) {
		return ErrDenied
	}
	if in.Action != "scan" && in.Action != "clean" {
		return errChanged
	}
	return queueCheck(ctx, actor, in)
}
func queueCheck(ctx context.Context, actor uint, in DuplicateRequest) error {
	action, id, confirmation := in.Action, in.ID, in.Confirmation
	duplicateLock.Lock()
	defer duplicateLock.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	row, data, err := loadScan(db)
	if err != nil {
		return err
	}
	if duplicateActive || row.Running != "" {
		return Message("检测或清理正在进行中")
	}
	var plan duplicatePlan
	if action == "clean" {
		for _, p := range data.Plans {
			if p.Item.ID == id {
				plan = p
				break
			}
		}
		if actor == 0 || id == "" || plan.Item.ID != id || confirmation != plan.Item.Name || plan.Item.Blocked != "" || data.Report.ScannedAt == nil || time.Since(*data.Report.ScannedAt) > 7*24*time.Hour {
			return Message("确认信息不符或结果已过期，请重新检测")
		}
		if plan.Archive != "" && !in.Offline {
			return Message("请确认平台外没有程序使用或写入此目录")
		}
	} else {
		if actor == 0 && row.Next.After(time.Now()) {
			return nil
		}
		row.Next = nextScan(time.Now())
	}
	row.Running = action
	row.Failure = ""
	row.Notice = ""
	duplicateProgress.Store(0)
	if db.Save(&row).Error != nil {
		return errStore
	}
	duplicateActive = true
	go finishCheck(global.GVA_DB, row, data, plan, actor)
	return nil
}

func finishCheck(db *gorm.DB, row DuplicateScan, data duplicateSnapshot, p duplicatePlan, actor uint) {
	ctx := context.Background()
	var err error
	target := "datasets"
	defer func() {
		if recover() != nil {
			err = errStore
		}
		result := "success"
		if err != nil {
			result = "failure"
			row.Failure = Reason(err)
			if row.Running == "clean" {
				row.Failure += "。请核对存储状态后重新检测"
			}
			data.Plans = nil
			data.Report.Reclaimable = 0
			for i := range data.Report.Candidates {
				data.Report.Candidates[i].Blocked = "请重新检测"
			}
		}
		_ = audit.RecordSystemTx(db, system.ComputeEvent{Policy: "library.v1", Action: "dataset.duplicate." + row.Running, Target: target, Result: result})
		raw, e := json.Marshal(data)
		if e != nil {
			row.Failure = errStore.Error()
			raw = nil
		}
		row.Payload = string(raw)
		row.Running = ""
		duplicateLock.Lock()
		defer duplicateLock.Unlock()
		duplicateActive = false
		for i := 0; i < 3; i++ {
			if db.Save(&row).Error == nil {
				return
			}
			time.Sleep(time.Second)
		}
	}()
	if row.Running == "scan" {
		data, err = findDuplicates(ctx, db, func(n int) { duplicateProgress.Store(int64(n)) })
		return
	}
	defer gpuguard.Enter(actor, "", "POST", "/instance/datasetDuplicates")()
	target = fmt.Sprintf("version/%d", p.Drop.ID)
	if p.Archive != "" {
		target = fmt.Sprintf("history/%d", p.Proof.Inode)
	}
	if err = p.clean(ctx, db, actor); err != nil {
		return
	}
	row.Notice = "已清理 " + p.Item.Name + "，保留 " + p.Item.Keep
	remaining := data.Report.Candidates
	plans := data.Plans
	data.Report.Candidates = nil
	data.Plans = nil
	data.Report.DuplicateBytes = 0
	data.Report.Reclaimable = 0
	byID := map[string]duplicatePlan{}
	for _, plan := range plans {
		byID[plan.Item.ID] = plan
	}
	for _, item := range remaining {
		if item.ID == p.Item.ID {
			continue
		}
		data.Report.Candidates = append(data.Report.Candidates, item)
		data.Report.DuplicateBytes += item.Allocated
		if plan, ok := byID[item.ID]; ok {
			data.Plans = append(data.Plans, plan)
			data.Report.Reclaimable += item.Allocated
		}
	}
}

func runDuplicateSchedule(ctx context.Context) {
	duplicateLock.Lock()
	db := global.GVA_DB.WithContext(ctx)
	var row DuplicateScan
	if db.Where("id=1").Limit(1).Find(&row).Error == nil {
		if row.ID == 0 {
			db.Create(&DuplicateScan{ID: 1, Next: nextScan(time.Now())})
		} else if row.Running != "" && !duplicateActive {
			db.Model(&row).Updates(map[string]any{"running": "", "payload": "", "failure": "上次任务中断，请检查存储并重新检测"})
		}
	}
	duplicateLock.Unlock()
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for ctx.Err() == nil {
		var r DuplicateScan
		if db.Select("id", "next", "running").Where("id=1").Limit(1).Find(&r).Error == nil && r.ID != 0 && r.Running == "" && !r.Next.After(time.Now()) {
			_ = queueCheck(ctx, 0, DuplicateRequest{Action: "scan"})
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
