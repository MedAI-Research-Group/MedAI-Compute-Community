package transfer

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	return filemanager.TransferSpec{Key: r.Key, Destination: j.Destination, Files: j.LibraryFiles(),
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
	if r.Job.Kind == "dataset" && r.Job.Storage == "ssd" {
		return instance.SSDTarget(ctx, kind, owner)
	}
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
	if j.Visibility == "public" {
		return j.MemberPublicRequest(&u) || j.publicAppend() && u.AuthorityId == system.MedAIMemberAuthority && u.ComputeRole == "member" && u.SessionVersion > 0
	}
	return u.AuthorityId == system.MedAIMemberAuthority && u.ComputeRole == "member" && u.SessionVersion > 0
}

func (j *Job) plan(ctx context.Context) error {
	if !j.authorized(ctx) {
		return errDenied
	}
	if j.Kind == "workspace" {
		return nil
	}
	if j.publicAppend() {
		return j.planPublicAppend(ctx)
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
	// Snapshot outstanding writes before reading kernel usage. A concurrent
	// write can temporarily overestimate, but cannot free space prematurely.
	reserved := map[string]int64{}
	var projectReserved int64
	publications.Range(func(key, value any) bool {
		r := value.(copyReservation)
		n := max(0, key.(*atomic.Int64).Load())
		reserved[r.device] += n
		if r.kind == kind && r.owner == owner {
			projectReserved += n
		}
		return true
	})
	capFn := capacity
	base, ssd := strings.CutPrefix(kind, "ssd-")
	if ssd {
		capFn = instance.SSDCapacity
	}
	quota, disk, device, err := capFn(ctx, base, owner)
	if err != nil {
		return -1, "", err
	}
	dev := strconv.FormatUint(device, 10)
	disk = max(0, disk-reserved[dev])
	quota = max(0, quota-projectReserved)
	var rows []Record
	db := global.GVA_DB.WithContext(ctx)
	if db.Select("pool", "owner_id", "remaining").Where("device = ? AND id <> ? AND remaining > 0", dev, exclude).Find(&rows).Error != nil {
		return -1, "", errStore
	}
	for _, r := range rows {
		disk = max(0, disk-r.Remaining)
		if r.Pool == kind && (base == "public" || r.OwnerID == owner) {
			quota = max(0, quota-r.Remaining)
		}
	}
	return min(quota, disk), dev, nil
}

func Space(ctx context.Context, owner uint) (map[string]int64, map[string]string) {
	reasons := map[string]string{}
	result := map[string]int64{}
	for _, kind := range []string{"workspace", "private", "public"} {
		id := owner
		if kind == "public" {
			id = 0
		}
		var err error
		result[kind], _, err = available(ctx, kind, id, 0)
		switch {
		case errors.Is(err, instance.ErrTransferQuotaDisabled):
			reasons[kind] = "disabled"
		case errors.Is(err, instance.ErrTransferQuotaUnset):
			reasons[kind] = "unset"
		case errors.Is(err, errStore):
			reasons[kind] = "reservations"
		case err != nil:
			reasons[kind] = "unavailable"
		}
	}
	if filemanager.SSDReady() {
		result["ssd-private"], _, _ = available(ctx, "ssd-private", owner, 0)
		result["ssd-public"], _, _ = available(ctx, "ssd-public", 0, 0)
	}
	return result, reasons
}

func DatasetSpace(ctx context.Context, kind string, owner uint, storage string) int64 {
	if storage == "ssd" {
		kind = "ssd-" + kind
	}
	n, _, err := available(ctx, kind, owner, 0)
	if err != nil {
		return -1
	}
	return n
}

func WithDatasetSpace(ctx context.Context, kind string, owner uint, storage string, size int64, fn func(context.Context) error) error {
	if storage == "ssd" {
		kind = "ssd-" + kind
	}
	return withCopySpace(ctx, kind, owner, size, fn)
}

// Only one controller writes this filesystem. A process restart also stops
// all copies. Durable review rows reacquire capacity before resuming.
var publications sync.Map // *atomic.Int64 -> copyReservation

type copyReservation struct {
	device, kind string
	owner        uint
}

func WithPublicSpace(ctx context.Context, size int64, publish func(context.Context) error) error {
	return withCopySpace(ctx, "public", 0, size, publish)
}

func WithPrivateSpace(ctx context.Context, owner uint, size int64, copyFiles func(context.Context) error) error {
	if owner == 0 {
		return errCapacity
	}
	return withCopySpace(ctx, "private", owner, size, copyFiles)
}

func withCopySpace(ctx context.Context, kind string, owner uint, size int64, publish func(context.Context) error) error {
	admission.Lock()
	free, dev, err := available(ctx, kind, owner, 0)
	if err != nil || size < 0 || free < size {
		admission.Unlock()
		return errCapacity
	}
	var remaining atomic.Int64
	remaining.Store(size)
	publications.Store(&remaining, copyReservation{dev, kind, owner})
	admission.Unlock()
	defer publications.Delete(&remaining)
	return publish(filemanager.WithPublicationProgress(ctx, &remaining))
}

func (r *Record) checkCapacity(ctx context.Context) error {
	kind, owner := r.Job.pool()
	if r.Job.Kind == "dataset" && r.Job.Storage == "ssd" {
		kind = "ssd-" + kind
	}
	n, dev, err := available(ctx, kind, owner, r.ID)
	if err != nil || n < r.Remaining || r.Device != "" && r.Device != dev {
		return errCapacity
	}
	r.Pool, r.Device = kind, dev
	return nil
}

func (r *Record) reserve(ctx context.Context, actor uint) error {
	j := &r.Job
	if _, err := j.prepareBase(ctx); err != nil {
		return err
	}
	if err := j.plan(ctx); err != nil {
		return err
	}
	j.BaseFiles = nil // Do not rewrite the inherited manifest on every chunk.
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
	if !j.publicAppend() {
		j.Reserved += j.BaseSize
	}
	r.Remaining = j.Reserved
	if err := r.checkCapacity(ctx); err != nil {
		return err
	}
	s, err := r.open(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	if !j.publicAppend() {
		if exists, err := s.TransferExists(specFor(r)); err != nil || exists {
			return errConflict
		}
	}
	// Only a pending application has an actual reviewer. A new self-service
	// task goes straight to reservation without fabricating an approval.
	if j.State == "pending" {
		j.ApprovedBy = actor
	}
	deadline := time.Now().UTC().Add(retention)
	j.ExpiresAt = &deadline
	if j.publicAppend() && j.OwnerID == actor {
		j.transition(actor, "waiting", "管理员直接追加，已预留新增文件的空间")
	} else if j.selfService() && j.Source == "local" {
		j.transition(actor, "waiting", "工作目录已预留空间，可以开始上传")
	} else if j.selfService() {
		j.transition(actor, "running", "正在复制到本人的工作目录")
	} else if j.Source == "ssh" {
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
