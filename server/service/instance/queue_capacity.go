package instance

import (
	"context"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
	"slices"
	"time"
)

// Only a scheduler holding provisionMu can spend a particular hold. A normal
// start on the same instance cannot bypass a pending confirmation.
type queueAdmission struct {
	shortUntil *time.Time
	id         uint
	inspect    bool
}
type queueAdmissionKey struct{}

func queueContext(ctx context.Context, id uint, inspect bool) context.Context {
	return context.WithValue(ctx, queueAdmissionKey{}, queueAdmission{id: id, inspect: inspect})
}
func activeRequests(db *gorm.DB) ([]model.GPURequest, error) {
	var rows []model.GPURequest
	err := db.Where("status IN ?", []string{"queued", "booked", "held", "starting", "authorization"}).Order("id").Find(&rows).Error
	return rows, err
}

func reserveQueueQuota(ctx context.Context, accounts map[uint]*quotaAccount, exclude uint) error {
	db := global.GVA_DB.WithContext(ctx)
	var rows []model.GPURequest
	if err := db.Where("status IN ?", []string{"held", "starting"}).Find(&rows).Error; err != nil {
		return err
	}
	own, _ := ctx.Value(queueAdmissionKey{}).(queueAdmission)
	for _, r := range rows {
		a := accounts[r.OwnerID]
		if a == nil || r.ID == own.id {
			continue
		}
		d := r.Extra
		if r.InstanceID == exclude {
			d = queueTarget(r.GPUs)
		}
		a.Reserved.CPU += d.CPU
		a.Reserved.MemoryGiB += d.MemoryGiB
		a.Reserved.GPU += d.GPU
		a.Reserved.Running += d.Running
	}
	return nil
}

func queueTarget(cards int64) amounts {
	return amounts{GPU: cards, CPU: 12 * cards, MemoryGiB: 24 * cards, Running: 1}
}

// Reserve fungible slots. Actual UUIDs are always checked again at handoff.
func withhold(r *nodeResources, d amounts, reason string, owner uint, borrow bool) {
	r.cpu = max(0, r.cpu-d.CPU)
	r.memory = max(0, r.memory-d.MemoryGiB)
	if d.GPU == 0 {
		return
	}
	// Select on a copy so an ineligible card stays available to its owner.
	view := *r
	view.cards = slices.Clone(r.cards)
	view.forMember(owner, borrow)
	for _, c := range view.cards {
		if d.GPU == 0 {
			break
		}
		if c.State == "available" {
			card := r.card(c.UUID)
			card.State, card.Reason = "reserved", reason
			d.GPU--
		}
	}
}

// New requests have no promised end time. Leave room for the peak of all
// confirmed overlapping bookings, counting adjacent windows only once.
func bookingPeak(rows []model.GPURequest, node uint, from time.Time, to *time.Time) int64 {
	var peak int64
	for _, a := range rows {
		if a.NodeID != node || a.Status != "booked" || a.StartsAt == nil {
			continue
		}
		at := *a.StartsAt
		if at.Before(from) {
			at = from
		}
		if to != nil && !at.Before(*to) {
			continue
		}
		var count int64
		for _, b := range rows {
			if b.NodeID == node && b.Status == "booked" && b.StartsAt != nil && b.EndsAt != nil && !at.Before(*b.StartsAt) && at.Before(*b.EndsAt) {
				count += b.GPUs
			}
		}
		peak = max(peak, count)
	}
	return peak
}

// A booking can only promise devices from the account's own pool.
// CPU and memory remain shared across all pools on the node.
func (r *nodeResources) bookings(rows []model.GPURequest, node uint) map[uint][]model.GPURequest {
	groups := map[uint][]model.GPURequest{}
	for _, q := range rows {
		if q.NodeID == node && q.Status == "booked" {
			pool := r.pool(q.OwnerID)
			groups[pool] = append(groups[pool], q)
		}
	}
	return groups
}

func reserveQueue(ctx context.Context, nodes map[int64]*nodeResources, exclude uint) error {
	db := global.GVA_DB.WithContext(ctx)
	rows, err := activeRequests(db)
	if err != nil {
		return err
	}
	own, _ := ctx.Value(queueAdmissionKey{}).(queueAdmission)
	var until *time.Time
	now := gpuNow(ctx)
	for i := range rows {
		if rows[i].ID == own.id {
			// A bounded handoff only competes with other bookings in its window.
			until = rows[i].EndsAt
			rows[i].Status = ""
			break
		}
	}
	for _, q := range rows {
		r := nodes[int64(q.NodeID)]
		if r == nil || q.ID == own.id {
			continue
		}
		switch q.Status {
		case "held", "starting":
			delta := q.Extra
			if q.InstanceID == exclude {
				delta = queueTarget(q.GPUs)
			}
			withhold(r, delta, "到号保留", q.OwnerID, q.AllowBorrow)
		case "queued":
			if !own.inspect && own.id == 0 && (q.StartsAt == nil || !q.StartsAt.After(now)) {
				withhold(r, amounts{GPU: q.GPUs}, "候补优先", q.OwnerID, q.AllowBorrow)
			}
		}
	}
	if !own.inspect {
		for node, r := range nodes {
			n := bookingPeak(rows, uint(node), now, until)
			if n > 0 {
				shared := queueTarget(n)
				shared.GPU = 0
				withhold(r, shared, "预约保留", 0, false)
				for pool, group := range r.bookings(rows, uint(node)) {
					peak := bookingPeak(group, uint(node), now, until)
					withhold(r, amounts{GPU: peak}, "预约保留", pool, false)
				}
			}
		}
	}
	return nil
}
