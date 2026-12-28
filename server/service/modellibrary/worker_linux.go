package modellibrary

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/audit"
	"gorm.io/gorm"
)

// The database owns the queue. Only the live byte counter is ephemeral:
// after a restart we discard the partial copy and verify the source again.
var publicationWake = make(chan struct{}, 1)
var progressByReview sync.Map // review ID -> *publicationProgress

type publicationProgress struct {
	mu     sync.Mutex
	stage  string
	copied int64
}

func (p *publicationProgress) setStage(stage string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stage = stage
}

func (p *publicationProgress) snapshot() (string, int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stage, p.copied
}

type progressWriter struct {
	dst      io.Writer
	progress *publicationProgress
}

func (w progressWriter) Write(b []byte) (int, error) {
	n, err := w.dst.Write(b)
	w.progress.mu.Lock()
	w.progress.copied += int64(n)
	w.progress.mu.Unlock()
	return n, err
}

func QueuePublication(db *gorm.DB, actor, id uint, action string) error {
	if actor == 0 || id == 0 || (action != "approve" && action != "retry") {
		return ErrDenied
	}
	from := "pending"
	if action == "retry" {
		from = "failed"
	}
	res := db.Model(&Review{}).Where("id = ? AND status = ?", id, from).
		Updates(map[string]any{"status": "publishing", "reviewer_id": actor, "reason": ""})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		var review Review
		if db.Select("status").First(&review, id).Error != nil {
			return ErrDenied
		}
		if review.Status != "publishing" && review.Status != "published" {
			return errDecision
		}
		return nil
	}
	revokeStreams(id)
	select {
	case publicationWake <- struct{}{}:
	default:
	}
	return nil
}

func RunPublications(ctx context.Context, db *gorm.DB, space PublicSpace) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		ProcessPublications(ctx, db, space)
		select {
		case <-ctx.Done():
			return
		case <-publicationWake:
		case <-ticker.C:
		}
	}
}

func ProcessPublications(ctx context.Context, db *gorm.DB, space PublicSpace) {
	db = db.WithContext(ctx)
	var ids []uint
	if db.Model(&Review{}).Where("status = ?", "publishing").Order("updated_at, id").Pluck("id", &ids).Error != nil {
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		processPublication(ctx, db, id, space)
	}
}

func processPublication(ctx context.Context, db *gorm.DB, id uint, space PublicSpace) {
	lock := &publishers[id%uint(len(publishers))]
	lock.Lock()
	defer lock.Unlock()
	var r Review
	if db.Where("status = ?", "publishing").First(&r, id).Error != nil {
		return
	}
	result := "success"
	if err := runPublication(ctx, db, r, space); err != nil {
		if ctx.Err() != nil {
			return
		}
		result = "failure"
	}
	_ = audit.RecordSystemTx(db, system.ComputeEvent{Action: "model.publish", Policy: "model.v1",
		Target: fmt.Sprintf("review/%d", id), OwnerID: r.OwnerID, Result: result})
}
