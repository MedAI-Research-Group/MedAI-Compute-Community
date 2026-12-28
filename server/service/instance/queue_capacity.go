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

// An exact hold never consumes a substitute card when its target is busy.
func (r *nodeResources) withholdChoices(choices []model.GPUChoice, reason string) int64 {
	var reserved int64
	for i := range r.cards {
		card := &r.cards[i]
		if (card.State == "available" || card.State == "held") && slices.Contains(choices, card.choice()) {
			card.State, card.Reason = "reserved", reason
			reserved++
		}
	}
	return reserved
}

func overlapsBooking(q model.GPURequest, from time.Time, to *time.Time) bool {
	return q.Status == "booked" && q.StartsAt != nil && q.EndsAt != nil &&
		q.EndsAt.After(from) && (to == nil || q.StartsAt.Before(*to))
}

// Reserve fungible slots. Prefer other cards within each priority class
// when the caller is asking for a specific device.
func withhold(r *nodeResources, d amounts, reason string, owner uint, borrow bool, avoid ...model.GPUChoice) {
	r.cpu = max(0, r.cpu-d.CPU)
	r.memory = max(0, r.memory-d.MemoryGiB)
	if d.GPU == 0 {
		return
	}
	// Select on a copy so an ineligible card stays available to its owner.
	view := *r
	view.cards = slices.Clone(r.cards)
	if len(avoid) > 0 {
		slices.SortStableFunc(view.cards, func(a, b GPUCard) int {
			left, right := slices.Contains(avoid, a.choice()), slices.Contains(avoid, b.choice())
			if left == right {
				return 0
			}
			if left {
				return 1
			}
			return -1
		})
	}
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

func (r *nodeResources) reserveBookings(rows []model.GPURequest, node uint, now time.Time, until *time.Time, avoid []model.GPUChoice) {
	peak := bookingPeak(rows, node, now, until)
	if peak == 0 {
		return
	}
	shared := queueTarget(peak)
	shared.GPU = 0
	withhold(r, shared, "预约保留", 0, false)
	for pool, group := range r.bookings(rows, node) {
		var reserved int64
		var automatic []model.GPURequest
		for _, q := range group {
			if len(q.GPUChoices) == 0 {
				automatic = append(automatic, q)
			} else if overlapsBooking(q, now, until) {
				reserved += r.withholdChoices(q.GPUChoices, "预约保留")
			}
		}
		// An unavailable named GPU cannot consume a different GPU. Across
		// adjacent slots the same reserved capacity can serve automatic jobs.
		extra := bookingPeak(group, node, now, until) - reserved
		if extra > 0 && len(automatic) > 0 {
			extra = min(extra, bookingPeak(automatic, node, now, until))
			withhold(r, amounts{GPU: extra}, "预约保留", pool, false, avoid...)
		}
	}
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
	// Place exact holds before assigning interchangeable slots. For an
	// unbounded start, protect the union of named cards across future slots.
	avoid := gpuChoices(ctx)
	for _, q := range rows {
		r := nodes[int64(q.NodeID)]
		if r == nil || q.ID == own.id || len(q.GPUChoices) == 0 {
			continue
		}
		switch q.Status {
		case "held", "starting":
			r.withholdChoices(q.GPUChoices, "到号保留")
		case "queued":
			if !own.inspect && own.id == 0 && (q.StartsAt == nil || !q.StartsAt.After(now)) {
				view := *r
				view.cards = slices.Clone(r.cards)
				view.forMember(q.OwnerID, q.AllowBorrow)
				if ids, err := view.resolveChoices(q.GPUChoices, q.GPUs); err == nil && view.respectsPublicPriority(ids, q.OwnerID) {
					r.withholdChoices(q.GPUChoices, "候补优先")
				}
			}
		}
	}
	if !own.inspect {
		for node, r := range nodes {
			r.reserveBookings(rows, uint(node), now, until, avoid)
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
			if len(q.GPUChoices) > 0 {
				delta.GPU = 0
			}
			withhold(r, delta, "到号保留", q.OwnerID, q.AllowBorrow, avoid...)
		case "queued":
			if len(q.GPUChoices) == 0 && !own.inspect && own.id == 0 && (q.StartsAt == nil || !q.StartsAt.After(now)) {
				withhold(r, amounts{GPU: q.GPUs}, "候补优先", q.OwnerID, q.AllowBorrow, avoid...)
			}
		}
	}
	return nil
}
