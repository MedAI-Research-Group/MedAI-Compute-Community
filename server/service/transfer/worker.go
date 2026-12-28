package transfer

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
)

var wake = make(chan struct{}, 1)

func notifyWorker() {
	select {
	case wake <- struct{}{}:
	default:
	}
}

// Run restores in-flight server copies, verifies completed uploads and retries
// durable cleanup independently of the submitting browser's lifetime.
func Run(ctx context.Context) {
	// Keep housekeeping independent of the two bounded copy/verification
	// workers. Deduplicate across periodic scans and explicit wakeups.
	var active sync.Map
	var workers sync.WaitGroup
	defer workers.Wait()
	work := make(chan uint)
	for range 2 {
		workers.Go(func() {
			for id := range work {
				if ctx.Err() == nil {
					runJob(ctx, id)
				}
				active.Delete(id)
			}
		})
	}
	defer close(work)
	var queue []uint
	scan := func() {
		scanJobs(ctx, func(id uint, heavy bool) {
			if _, busy := active.Load(id); busy {
				return
			}
			if !heavy {
				runJob(ctx, id)
				return
			}
			active.Store(id, true)
			queue = append(queue, id)
		})
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	scan()
	for ctx.Err() == nil {
		var send chan uint
		var next uint
		if len(queue) > 0 {
			send, next = work, queue[0]
		}
		select {
		case <-ctx.Done():
			return
		case send <- next:
			queue = queue[1:]
		case <-wake:
			scan()
		case <-tick.C:
			scan()
		}
	}
}

func recoverJobs(ctx context.Context) {
	scanJobs(ctx, func(id uint, _ bool) { runJob(ctx, id) })
}

func scanJobs(ctx context.Context, schedule func(uint, bool)) {
	var rows []Record
	if global.GVA_DB.WithContext(ctx).Select("id", "state", "cleanup", "summary").Where("cleanup = ? OR state IN ?", true, []string{"preparing", "running", "waiting", "paused", "failed", "verifying"}).Order("id").Find(&rows).Error != nil {
		return
	}
	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		var j Job
		known := row.Summary != "" && json.Unmarshal([]byte(row.Summary), &j) == nil && row.State == j.State
		if known && !row.Cleanup && row.State == "failed" && j.ExpiresAt == nil {
			continue
		}
		heavy := !row.Cleanup && (row.State == "verifying" || row.State == "running" && (!known || !j.clientUpload()))
		schedule(row.ID, heavy)
	}
}

func runJob(ctx context.Context, id uint) {
	mu := jobLock(id)
	mu.Lock()
	r, err := load(ctx, 0, true, id)
	if err != nil {
		mu.Unlock()
		return
	}
	j := &r.Job
	switch {
	case j.State == "preparing" && (j.SSHCodeExpiresAt == nil || !time.Now().Before(*j.SSHCodeExpiresAt)):
		j.transition(0, "expired", "未收到文件清单，SSH 上传码已过期，请重新申请")
		_ = r.save(ctx)
	case r.Cleanup:
		_ = r.cleanup(ctx)
	case j.State == "verifying":
		_ = r.finish(ctx)
	case j.ExpiresAt != nil && !j.admitted():
		_ = r.end(ctx, 0, "expired", "保留期限已过，请重新申请")
	case j.ExpiresAt != nil && j.revoked(ctx):
		_ = r.end(ctx, 0, "failed", "来源授权已撤销，请重新申请")
	case j.State == "running" && !j.clientUpload():
		mu.Unlock()
		err = copyFiles(ctx, j)
		mu.Lock()
		r, loadErr := load(ctx, 0, true, id)
		if loadErr == nil && r.Job.State == "running" {
			if err != nil {
				_ = r.failure(ctx, err)
			} else {
				_ = r.finish(ctx)
			}
		}
	}
	mu.Unlock()
}

func grantValid(ctx context.Context, j *Job) bool {
	var g Grant
	if global.GVA_DB.WithContext(ctx).Where("owner_id = ? AND source = ?", j.OwnerID, j.Source).First(&g, j.SourceID).Error != nil {
		return false
	}
	_, _, err := profileFor(g)
	return err == nil && g.Binding != ""
}

func copyFiles(ctx context.Context, j *Job) error {
	if err := CheckSource(ctx, j); err != nil {
		return err
	}
	b := make([]byte, ChunkSize)
	for i, f := range j.Files {
		if f.Received == f.Size {
			continue
		}
		src, err := OpenSource(ctx, j, f)
		if err != nil {
			return err
		}
		err = copyFile(ctx, j, i, src, b)
		src.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func copyFile(ctx context.Context, j *Job, i int, src io.Reader, b []byte) error {
	f := j.Files[i]
	for offset := f.Received; offset < f.Size; {
		buf := b[:min(int64(len(b)), f.Size-offset)]
		if _, err := io.ReadFull(src, buf); err != nil {
			return errSource
		}
		n, err := writeChunk(ctx, j.OwnerID, j.ID, i, offset, buf, false)
		if err != nil {
			return err
		}
		offset = n
	}
	return nil
}
