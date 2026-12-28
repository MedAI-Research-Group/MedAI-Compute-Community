package instance

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

type QueueInput struct {
	GPUChoices                                 []model.GPUChoice `json:"gpuChoices,omitempty"`
	IdleCandidate                              string            `json:"idleCandidate,omitempty" binding:"max=64"`
	AllowBorrow                                bool              `json:"allowBorrow,omitempty"`
	minutes                                    int
	training                                   bool
	Action                                     string
	RequestID                                  string `binding:"required,max=100"`
	ID, InstanceID, Version                    uint
	GPUs                                       int64
	StartsAt, EndsAt                           *time.Time
	AutoStart, AllowSwitch, ShortJob, Waitlist bool
	Policy                                     model.GPUQueuePolicy
	Reason                                     string
}
type queueReport struct {
	Capacity *gpuCapacity         `json:"capacity,omitempty"`
	Admin    bool                 `json:"admin"`
	Requests []model.GPURequest   `json:"requests"`
	Policy   model.GPUQueuePolicy `json:"policy"`
}

var errQueueChanged = errors.New("请求已变化或无法操作，请刷新队列")

func queuePolicy(db *gorm.DB) (model.GPUQueuePolicy, error) {
	var p model.GPUQueuePolicy
	r := db.Limit(1).Find(&p)
	if r.RowsAffected == 0 {
		p = model.GPUQueuePolicy{ID: 1, FairHours: 168, StarveMinutes: 60, MaxCards: 2}
	}
	if p.MaxRenewals == nil {
		limit := 1
		p.MaxRenewals = &limit
	}
	return p, r.Error
}

func queueOrder(db *gorm.DB, rows []model.GPURequest, p model.GPUQueuePolicy, now time.Time) {
	usage := map[uint]float64{}
	counts := map[int64]int{}
	for _, r := range rows {
		counts[r.CreatedAt.UnixNano()]++
	}
	for _, r := range rows {
		if counts[r.CreatedAt.UnixNano()] > 1 {
			usage[r.OwnerID] = RecentCardHours(db, r.OwnerID, now.Add(-time.Duration(p.FairHours)*time.Hour))
		}
	}
	rank := func(r model.GPURequest) int {
		switch r.Status {
		case "held", "starting":
			return 0
		case "booked":
			if !r.StartsAt.After(now) {
				return 1
			}
			return 4
		}
		if r.StartsAt != nil && r.StartsAt.After(now) {
			return 4
		}
		if r.Priority {
			return 2
		}
		return 3
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		if usage[a.OwnerID] != usage[b.OwnerID] {
			return usage[a.OwnerID] < usage[b.OwnerID]
		}
		return a.ID < b.ID
	})
}
func (r *nodeResources) compete(a, b model.GPURequest) bool {
	if a.NodeID != b.NodeID {
		return false
	}
	if len(a.GPUChoices) > 0 && len(b.GPUChoices) > 0 {
		return choicesOverlap(a.GPUChoices, b.GPUChoices)
	}
	x, y := r.pool(a.OwnerID), r.pool(b.OwnerID)
	return x == y || x == 0 && a.AllowBorrow || y == 0 && b.AllowBorrow
}

// Use the same position in the training view and the queue. An unrelated
// private pool cannot put someone ahead of a public-only request.
func queuePositions(db *gorm.DB, rows []model.GPURequest, now time.Time) error {
	nodes := map[uint]*nodeResources{}
	for i, q := range rows {
		if q.Status != "queued" {
			continue
		}
		r := nodes[q.NodeID]
		if r == nil {
			owners, _, err := gpuSharingRows(db, q.NodeID, now)
			if err != nil {
				return err
			}
			r = &nodeResources{owners: owners}
			nodes[q.NodeID] = r
		}
		ahead := 0
		for _, prior := range rows[:i] {
			if prior.Status == "queued" && r.compete(prior, q) {
				ahead++
			}
		}
		rows[i].Ahead, rows[i].Position = ahead, ahead+1
		if q.TrainingRunID != 0 {
			for _, booking := range rows {
				if booking.Status == "booked" && booking.EndsAt != nil && booking.EndsAt.After(now) && r.compete(q, booking) {
					rows[i].Reason += "，已确认的预约优先，需留足预约容量"
					break
				}
			}
		}
	}
	return nil
}

func QueueStatus(ctx context.Context, uid uint, admin bool) (queueReport, error) {
	db := global.GVA_DB.WithContext(ctx)
	p, err := queuePolicy(db)
	out := queueReport{Admin: admin, Policy: p, Requests: []model.GPURequest{}}
	if err != nil {
		return out, err
	}
	rows, err := activeRequests(db)
	if err != nil {
		return out, err
	}
	queueOrder(db, rows, p, time.Now())
	if err := queuePositions(db, rows, time.Now()); err != nil {
		return out, err
	}
	for _, r := range rows {
		if admin || r.OwnerID == uid {
			out.Requests = append(out.Requests, r)
		}
	}
	var past []model.GPURequest
	q := db.Where("finished_at IS NOT NULL")
	if !admin {
		q = q.Where("owner_id = ?", uid)
	}
	err = q.Order("finished_at DESC").Limit(20).Find(&past).Error
	out.Requests = append(out.Requests, past...)
	for i := range out.Requests {
		out.Requests[i].Mine = out.Requests[i].OwnerID == uid
	}
	// Capacity is advisory. A failed probe must not hide pending requests.
	if nodes, probeErr := gpuInventoryFor(ctx, uid); probeErr == nil {
		out.Capacity = memberGPUCapacity(nodes)
	} else {
		out.Capacity = &gpuCapacity{Paused: true}
	}
	return out, err
}
func saveRequest(db *gorm.DB, r *model.GPURequest) error {
	if r.TrainingRunID != 0 && r.FinishedAt != nil && r.Status != "started" {
		return db.Transaction(func(tx *gorm.DB) error {
			if err := persistRequest(tx, r); err != nil {
				return err
			}
			return finishQueuedTraining(tx, r)
		})
	}
	return persistRequest(db, r)
}

func persistRequest(db *gorm.DB, r *model.GPURequest) error {
	old := r.Version
	r.Version++
	if old == 0 {
		var scope reportIdentity
		if err := reportIdentities(db).Where("sys_users.id = ?", r.OwnerID).Scan(&scope).Error; err != nil {
			return err
		}
		r.OwnerSubject, r.WorkspaceID = scope.OwnerSubject, scope.WorkspaceID
		return db.Create(r).Error
	}
	result := db.Model(r).Where("version = ?", old).Select("*").Updates(r)
	if result.Error != nil || result.RowsAffected != 1 {
		return errQueueChanged
	}
	return nil
}
func finishRequest(r *model.GPURequest, now time.Time, status, reason string) {
	r.FinishedAt = &now
	r.Status = status
	r.Reason = reason
}

func ChangeQueue(ctx context.Context, uid uint, admin bool, in QueueInput) error {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	now := time.Now().UTC()
	if uid == 0 || strings.TrimSpace(in.RequestID) == "" || len(in.RequestID) > 100 {
		return errQueueChanged
	}
	if in.IdleCandidate != "" && (in.Action != "join" || in.StartsAt != nil || in.EndsAt != nil || in.ShortJob || len(in.IdleCandidate) != 64) {
		return errQueueChanged
	}
	payload, _ := json.Marshal(in)
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(payload))
	var prior model.QueueCommand
	found := db.Where("actor = ? AND request_id = ?", uid, in.RequestID).Limit(1).Find(&prior)
	if found.Error != nil {
		return errQueueChanged
	}
	if found.RowsAffected > 0 {
		if prior.Fingerprint == fingerprint {
			return nil
		}
		return errQueueChanged
	}
	cmd := model.QueueCommand{Actor: uid, RequestID: in.RequestID, Action: in.Action, Fingerprint: fingerprint}
	p, err := queuePolicy(db)
	if err != nil {
		return errQueueChanged
	}
	var r model.GPURequest
	if in.Action == "policy" {
		v := in.Policy
		if !admin || v.FairHours < 1 || v.FairHours > 8760 || v.StarveMinutes < 1 || v.StarveMinutes > 43200 || v.MaxCards < 1 || v.MaxCards > 128 || v.MaxRenewals != nil && (*v.MaxRenewals < 0 || *v.MaxRenewals > 24) {
			return errors.New("无权修改或策略值超出范围")
		}
		if v.MaxRenewals == nil {
			v.MaxRenewals = p.MaxRenewals
		}
		v.ID = 1
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Save(&v).Error; err != nil {
				return errQueueChanged
			}
			return tx.Create(&cmd).Error
		})
	}
	if in.Action == "book" || in.Action == "join" {
		if in.ID != 0 || in.Version != 0 || (in.Action == "book") != (in.StartsAt != nil) {
			return errQueueChanged
		}
		r.OwnerID = uid
	} else {
		if in.ID == 0 || db.First(&r, in.ID).Error != nil || r.Version != in.Version || r.FinishedAt != nil || r.Status == "starting" {
			return errQueueChanged
		}
		if r.OwnerID != uid && !(admin && (in.Action == "prioritize" || in.Action == "cancel")) {
			return errQueueChanged
		}
		if r.TrainingRunID != 0 && (in.Action == "update" || in.Action == "claim") {
			return errors.New("训练由平台自动领取，如需修改请先撤回训练")
		}
	}
	switch in.Action {
	case "reschedule":
		if r.TrainingRunID == 0 || r.StartsAt == nil || r.ShortJob || in.StartsAt == nil || in.EndsAt == nil || (r.Status != "booked" && r.Status != "queued" && r.Status != "authorization") {
			return errQueueChanged
		}
		cmd.Target = r.ID
		return rescheduleTraining(ctx, db, r, in, cmd, p, now)
	case "prioritize":
		if admin && r.OwnerID == uid {
			return errors.New("不能提高自己申请的优先级")
		}
		if !admin || r.Status != "queued" || strings.TrimSpace(in.Reason) == "" || len(in.Reason) > 600 {
			return errQueueChanged
		}
		r.Priority = true
		cmd.Reason = in.Reason
		r.Reason = "管理员调整优先级"
	case "cancel":
		finishRequest(&r, now, "cancelled", "已取消，资源已归还")
	case "join", "book", "update":
		if r.Status == "held" {
			return errQueueChanged
		}
		if err := prepareQueue(ctx, db, &r, in, p, now); err != nil {
			return err
		}
	case "claim":
		if r.Status != "held" || r.Deadline == nil || !now.Before(*r.Deadline) {
			return errQueueChanged
		}
		if err := claimQueue(ctx, &r, in.AllowSwitch, false, now); err != nil {
			return err
		}
	default:
		return errQueueChanged
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if in.Action != "claim" {
			if err := saveRequest(tx, &r); err != nil {
				return errQueueChanged
			}
		}
		cmd.Target = r.ID
		if tx.Create(&cmd).Error != nil {
			return errQueueChanged
		}
		return nil
	})
	// The receipt is durable. A transient dispatch error leaves the request
	// queued for the regular sweep, so do not invite a second submission.
	if err == nil && in.IdleCandidate != "" {
		if dispatchErr := processQueueLocked(ctx, time.Now); dispatchErr != nil {
			global.GVA_LOG.Warn("闲置卡申请已受理，等待下轮调度", zap.Uint("request", r.ID), zap.Error(dispatchErr))
		}
	}
	return err
}
