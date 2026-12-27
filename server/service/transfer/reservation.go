package transfer

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

var (
	// The platform runs one storage controller for the local filesystem.
	admission sync.Mutex
	capacity  = instance.TransferCapacity
	target    = instance.TransferTarget
)

func specFor(r *Record) filemanager.TransferSpec {
	j := &r.Job
	library := j.Kind != "workspace"
	return filemanager.TransferSpec{Key: r.Key, Destination: j.Destination, Files: j.Files,
		Folder: j.Folder || library && !j.Extract, Extract: j.Extract, ExpandedSize: j.ExpandedSize, Library: library}
}

func (j *Job) pool() (string, uint) {
	if j.Kind == "workspace" {
		return "workspace", j.OwnerID
	}
	if j.Visibility == "public" {
		return "public", 0
	}
	return "private", j.OwnerID
}

func (r *Record) open(ctx context.Context) (*filemanager.Scope, error) {
	kind, owner := r.Job.pool()
	s, err := target(ctx, kind, owner, r.Job.DirectoryID)
	if err != nil {
		return nil, errCapacity
	}
	return s, nil
}

func (j *Job) authorized(ctx context.Context) bool {
	var u system.SysUser
	if global.GVA_DB.WithContext(ctx).First(&u, j.OwnerID).Error != nil || !u.ComputeAccessEnabled() {
		return false
	}
	if u.AuthorityId == system.MedAIAdminAuthority {
		return true
	}
	return j.Visibility != "public" && u.AuthorityId == system.MedAIMemberAuthority && u.ComputeRole == "member" && u.SessionVersion > 0
}

func (j *Job) plan(ctx context.Context) error {
	if !j.authorized(ctx) {
		return errDenied
	}
	if j.Kind == "workspace" {
		return nil
	}
	adapter, ok := libraries[j.Kind]
	if !ok {
		return errors.New("资源库交付服务未就绪，请联系管理员")
	}
	destination, err := adapter.plan(ctx, j)
	if err != nil || destination == "" || !sourcePathOK(destination) || j.Destination != "" && j.Destination != destination {
		return errConflict
	}
	j.Destination = destination
	return nil
}

// available subtracts only reservations not reflected in the kernel counters.
// Both private libraries share the same owner project. Disk availability also
// includes outstanding bytes for other projects on this filesystem.
func available(ctx context.Context, kind string, owner uint, exclude uint) (int64, string, error) {
	quota, disk, device, err := capacity(ctx, kind, owner)
	if err != nil {
		return -1, "", errCapacity
	}
	dev := strconv.FormatUint(device, 10)
	var rows []Record
	db := global.GVA_DB.WithContext(ctx)
	if db.Select("pool", "owner_id", "remaining").Where("device = ? AND id <> ? AND remaining > 0", dev, exclude).Find(&rows).Error != nil {
		return -1, "", errStore
	}
	for _, r := range rows {
		disk = max(0, disk-r.Remaining)
		if r.Pool == kind && (kind == "public" || r.OwnerID == owner) {
			quota = max(0, quota-r.Remaining)
		}
	}
	return min(quota, disk), dev, nil
}

func Space(ctx context.Context, owner uint, admin bool) map[string]int64 {
	result := map[string]int64{}
	for _, kind := range []string{"workspace", "private", "public"} {
		id := owner
		if kind == "public" {
			if !admin {
				continue
			}
			id = 0
		}
		result[kind], _, _ = available(ctx, kind, id, 0)
	}
	return result
}

// WithPublicSpace coordinates library publication with upload approvals.
func WithPublicSpace(ctx context.Context, size int64, publish func() error) error {
	admission.Lock()
	defer admission.Unlock()
	free, _, err := available(ctx, "public", 0, 0)
	if err != nil || size < 0 || free < size {
		return errCapacity
	}
	return publish()
}

func (r *Record) checkCapacity(ctx context.Context) error {
	kind, owner := r.Job.pool()
	n, dev, err := available(ctx, kind, owner, r.ID)
	if err != nil || n < r.Remaining || r.Device != "" && r.Device != dev {
		return errCapacity
	}
	r.Pool, r.Device = kind, dev
	return nil
}

func (r *Record) approve(ctx context.Context, actor uint) error {
	j := &r.Job
	if err := j.plan(ctx); err != nil {
		return err
	}
	if !j.clientUpload() {
		if err := CheckSource(ctx, j); err != nil {
			return err
		}
	}
	admission.Lock()
	defer admission.Unlock()
	// Temporary payload becomes the destination by rename. Extraction needs
	// space for both the original archive and its bounded output.
	j.Reserved = j.Size + j.ExpandedSize
	r.Remaining = j.Reserved
	if err := r.checkCapacity(ctx); err != nil {
		return err
	}
	s, err := r.open(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	if exists, err := s.TransferExists(specFor(r)); err != nil || exists {
		return errConflict
	}
	j.ApprovedBy = actor
	deadline := time.Now().UTC().Add(retention)
	j.ExpiresAt = &deadline
	if j.Source == "ssh" {
		j.transition(actor, "waiting", "已批准，等待源服务器通过 SSH 上传")
	} else if j.Source == "local" {
		j.transition(actor, "waiting", "已批准，请在原设备确认并开始传输")
	} else {
		j.transition(actor, "running", "已批准，服务器将自动传输")
	}
	if err := r.save(ctx); err != nil {
		return err
	}
	if j.State == "running" {
		notifyWorker()
	}
	return nil
}

func (r *Record) cleanup(ctx context.Context) error {
	s, err := r.open(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	if err = s.RemoveTransfer(specFor(r)); err != nil {
		return errors.New("暂存清理尚未完成")
	}
	r.Cleanup = false
	return r.save(ctx)
}

func (r *Record) end(ctx context.Context, actor uint, state, text string) error {
	j := &r.Job
	j.transition(actor, state, text)
	j.Reserved, j.ExpiresAt, r.Remaining, r.Cleanup = 0, nil, 0, true
	r.Publishing = false
	if err := r.save(ctx); err != nil {
		return err
	}
	// Cleanup is durable. Retry after restart if storage is temporarily offline.
	if r.cleanup(ctx) != nil {
		notifyWorker()
	}
	return nil
}
