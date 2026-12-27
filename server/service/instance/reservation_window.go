package instance

import (
	"context"
	"slices"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

type ReservationWindow struct {
	From   time.Time         `json:"from"`
	To     time.Time         `json:"to"`
	Slots  []ReservationSlot `json:"slots"`
	Reason string            `json:"reason,omitempty"`
}

type ReservationSlot struct {
	NodeID    uint                `json:"nodeId"`
	From      time.Time           `json:"from"`
	To        time.Time           `json:"to"`
	Available *int64              `json:"available"`
	Confirmed int64               `json:"confirmed"`
	Waiting   int64               `json:"waiting"`
	Members   []ReservationMember `json:"members,omitempty"`
	Reason    string              `json:"reason,omitempty"`
}

type ReservationMember struct {
	OwnerID uint  `json:"ownerId"`
	Cards   int64 `json:"cards"`
	Waiting bool  `json:"waiting"`
}

// LoadReservations uses the same live grants as the enclosing usage report.
// Keep capacity global even when the viewer filters to one member.
func (r *GPUReport) LoadReservations(ctx context.Context, f UsageFilter) {
	if !r.Admin && len(r.Owners) < 2 || f.Device != "" {
		return
	}
	provisionMu.Lock()
	defer provisionMu.Unlock()
	now := time.Now().In(usageZone)
	w := &ReservationWindow{From: now, To: now.AddDate(0, 0, 7), Reason: "无法核对节点或预约记录，容量未知"}
	r.Reservations = w
	db := global.GVA_DB.WithContext(ctx)
	var nodes []computenode.ComputeNode
	q := db.Where("docker_address = ? AND gpu_count > 0", localDockerAddress)
	if f.Node != 0 {
		q = q.Where("id = ?", f.Node)
	}
	if q.Order("id").Find(&nodes).Error != nil {
		return
	}
	if len(nodes) == 0 {
		w.Reason = "当前范围没有可核对的 GPU 节点"
		return
	}
	rows, err := activeRequests(db)
	if err != nil {
		return
	}
	// Capacity includes every booking, even when its identity must be withheld.
	if !r.Admin && f.Subjects != nil {
		var ids []uint
		if f.snapshots(db.Model(&model.GPURequest{})).Where("owner_id IN ? AND status IN ?", r.Owners, []string{"queued", "booked", "held", "starting"}).Order("id").Pluck("id", &ids).Error != nil {
			return
		}
		for i := range rows {
			if _, ok := slices.BinarySearch(ids, rows[i].ID); !ok {
				rows[i].OwnerID = 0
			}
		}
	}
	// Inspection already withholds holds and starting requests, but neither
	// future booking peaks nor waitlists. Deduct only booked rows below.
	free, err := remainingResources(queueContext(ctx, 0, true), nodes, 0)
	w.Reason = ""
	for _, node := range nodes {
		var capacity *int64
		reason := "节点库存、引擎或设备归属未核实"
		if !value(node.IsOnShelf) {
			reason = "节点已下架"
		} else if res := free[int64(node.ID)]; err == nil && res != nil && !res.gpuUnavailable {
			n := max(0, min(res.gpuSlots(instanceSpec{}), res.cpu/12, res.memory/24))
			capacity = &n
			reason = ""
		}
		w.addNode(node.ID, rows, capacity, reason, func(id uint) bool {
			return (f.Owner == 0 || f.Owner == id) && (r.Admin || slices.Contains(r.Owners, id))
		})
	}
}

func (w *ReservationWindow) addNode(node uint, rows []model.GPURequest, capacity *int64, reason string, visible func(uint) bool) {
	bounds := []time.Time{w.From, w.To}
	var bookings []model.GPURequest
	for _, q := range rows {
		if q.Status == "authorization" || q.NodeID != node || q.StartsAt == nil || q.EndsAt == nil || !q.StartsAt.Before(*q.EndsAt) || !q.StartsAt.Before(w.To) || !q.EndsAt.After(w.From) {
			continue
		}
		bookings = append(bookings, q)
		for _, at := range []time.Time{*q.StartsAt, *q.EndsAt} {
			if at.After(w.From) && at.Before(w.To) {
				bounds = append(bounds, at.In(usageZone))
			}
		}
	}
	slices.SortFunc(bounds, time.Time.Compare)
	bounds = slices.CompactFunc(bounds, time.Time.Equal)
	for i, at := range bounds[:len(bounds)-1] {
		s := ReservationSlot{NodeID: node, From: at, To: bounds[i+1], Reason: reason}
		var booked int64
		for _, q := range bookings {
			if at.Before(*q.StartsAt) || !at.Before(*q.EndsAt) {
				continue
			}
			if q.Status == "queued" {
				s.Waiting += q.GPUs
			} else {
				s.Confirmed += q.GPUs
			}
			if q.Status == "booked" {
				booked += q.GPUs
			}
			if visible(q.OwnerID) {
				s.Members = append(s.Members, ReservationMember{q.OwnerID, q.GPUs, q.Status == "queued"})
			}
		}
		if capacity != nil {
			left := max(0, *capacity-booked)
			s.Available = &left
			if booked > *capacity {
				s.Reason = "确认预约超过当前可调度容量"
			}
		}
		w.Slots = append(w.Slots, s)
	}
}
