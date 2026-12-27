package instance

import (
	"context"
	"slices"
)

type borrowKey struct{}

// WithGPUBorrowing carries consent for this admission only. Identity always
// comes from the instance, independently of whoever initiated the action.
func WithGPUBorrowing(ctx context.Context, allow bool) context.Context {
	return context.WithValue(ctx, borrowKey{}, allow)
}
func borrowing(ctx context.Context) bool { return ctx.Value(borrowKey{}) == true }

// Public users share pool zero. Contributors have a private pool, even
// when all their devices are missing or unavailable.
func (r *nodeResources) pool(owner uint) uint {
	for _, row := range r.owners {
		if row.OwnerID == owner {
			return owner
		}
	}
	return 0
}

func (r *nodeResources) eligible(id string, pool uint, borrow bool) bool {
	if len(r.owners) == 0 {
		return true
	}
	if h, ok := r.holds[id]; ok && (h.Status != "held" || h.OwnerID != pool || pool == 0) {
		return false
	}
	row, known := r.owners[id]
	return known && (row.OwnerID == pool || pool == 0 && borrow)
}

func (r *nodeResources) rank(id string) int {
	if r.holds[id].Status == "held" {
		return -1
	}
	if r.owners[id].OwnerID != 0 {
		return 1
	}
	return 0
}

func (r *nodeResources) forMember(owner uint, borrow bool) {
	if len(r.owners) == 0 {
		return
	}
	pool := r.pool(owner)
	r.gpuCount = 0
	for i := range r.cards {
		c := &r.cards[i]
		if !r.eligible(c.UUID, pool, borrow) {
			c.State = "ineligible"
		} else {
			r.gpuCount++
			if c.State == "held" {
				c.State = "available"
			}
		}
	}
	slices.SortStableFunc(r.cards, func(a, b GPUCard) int { return r.rank(a.UUID) - r.rank(b.UUID) })
}
func (r *nodeResources) cost(ids []string) int {
	n := 0
	for _, id := range ids {
		n += r.rank(id)
	}
	return n
}
