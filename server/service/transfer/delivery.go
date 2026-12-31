package transfer

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"

	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
)

// AcceptsChunk is checked before reading the HTTP body and again under the job lock.
func (j *Job) AcceptsChunk(local bool, index int, offset int64) bool {
	return j.State == "running" && j.admitted() && j.Source != "ssh" && (j.Source == "local") == local &&
		index >= 0 && index < len(j.Files) && offset >= 0 && offset <= j.Files[index].Received
}

func Chunk(ctx context.Context, owner, id uint, index int, offset int64, b []byte) (int64, error) {
	return writeChunk(ctx, owner, id, index, offset, b, true)
}

func writeChunk(ctx context.Context, owner, id uint, index int, offset int64, b []byte, local bool) (int64, error) {
	mu := jobLock(id)
	mu.Lock()
	defer mu.Unlock()
	r, err := load(ctx, owner, false, id)
	if err != nil {
		return 0, err
	}
	j := &r.Job
	if owner == 0 || !j.AcceptsChunk(local, index, offset) || !j.authorized(ctx) {
		return 0, errDenied
	}
	if len(b) == 0 || len(b) > ChunkSize {
		return 0, errInvalid
	}
	if offset > j.Files[index].Size-int64(len(b)) {
		return 0, errors.New("分片不连续或超出申请范围")
	}
	if j.registeredSource() {
		grantGate.RLock()
		defer grantGate.RUnlock()
		if !grantValid(ctx, j) {
			return 0, errSource
		}
	}
	if err = r.stageBytes(ctx, index, offset, b); err != nil {
		return 0, err
	}
	return j.Files[index].Received, nil
}

// The caller holds the job lock and has checked the transport and offsets.
// An SSH block can span many small files. Persist the manifest once per block.
func (r *Record) stageBytes(ctx context.Context, index int, offset int64, b []byte) error {
	if err := r.checkCapacity(ctx); err != nil {
		return r.failure(ctx, err)
	}
	s, err := r.open(ctx)
	if err != nil {
		return r.failure(ctx, err)
	}
	defer s.Close()
	j := &r.Job
	before := j.Received
	for len(b) > 0 {
		if index >= len(j.Files) {
			return errInvalid
		}
		f := &j.Files[index]
		n := min(int64(len(b)), f.Size-offset)
		if n < 0 {
			return errInvalid
		}
		if n > 0 {
			if err = s.WriteTransfer(ctx, specFor(r), index, offset, b[:n]); err != nil {
				if errors.Is(err, filemanager.ErrTransferContent) {
					return errors.New("分片与已确认的内容不一致")
				}
				return r.failure(ctx, errors.New("暂存写入失败，请检查可用空间后重试"))
			}
			if end := offset + n; end > f.Received {
				j.Received += end - f.Received
				f.Received = end
				r.Remaining = max(0, j.Reserved-j.Received)
			}
			b = b[n:]
		}
		index++
		offset = 0
	}
	if j.Received != before {
		return r.save(ctx)
	}
	return nil
}

func (r *Record) failure(ctx context.Context, cause error) error {
	if ctx.Err() != nil {
		return cause
	}
	if r.Job.revoked(ctx) {
		if err := r.end(ctx, 0, "failed", "来源授权已撤销，请重新申请"); err != nil {
			return err
		}
		return errSource
	}
	r.Job.transition(0, "failed", cause.Error())
	if err := r.save(ctx); err != nil {
		return err
	}
	return cause
}

func (r *Record) finish(ctx context.Context) error {
	j := &r.Job
	if j.Received != j.Size {
		return errors.New("还有文件未传完，请从确认的进度继续")
	}
	if j.State != "verifying" {
		j.transition(0, "verifying", "正在核对文件清单和内容")
		if err := r.save(ctx); err != nil {
			return err
		}
	}
	s, err := r.open(ctx)
	if err != nil {
		if !r.Publishing && !j.admitted() {
			return r.end(ctx, 0, "expired", "保留期限已过，存储恢复后将清理暂存")
		}
		return err
	}
	defer s.Close()
	spec := specFor(r)
	if j.publicAppend() {
		return r.finishPublicAppend(ctx, s, spec)
	}
	published, err := s.TransferPublished(spec)
	if err != nil {
		if !r.Publishing && !j.admitted() {
			return r.end(ctx, 0, "expired", "保留期限已过，请重新申请")
		}
		return errConflict
	}
	if !published {
		r.Publishing = false
		if !j.admitted() {
			return r.end(ctx, 0, "expired", "保留期限已过，请重新申请")
		}
		base, baseErr := j.prepareBase(ctx)
		if baseErr != nil {
			return r.failure(ctx, baseErr)
		}
		spec = specFor(r)
		if err = r.planAndVerify(ctx, s, spec, base); err != nil {
			return err
		}
		// A crash after rename can leave the database behind the filesystem.
		// Retain the receipt until we can distinguish this from a pre-rename crash.
		r.Publishing = true
		if err = r.save(ctx); err != nil {
			return err
		}
		if err = r.publish(ctx, s, spec); err != nil {
			if ok, check := s.TransferPublished(spec); check != nil {
				return errConflict
			} else if !ok {
				r.Publishing = false
				return r.failure(ctx, err)
			}
		}
	}
	if j.Kind == "workspace" {
		dir := j.Destination
		if !j.Folder {
			dir = path.Dir(dir)
			if dir == "." {
				dir = ""
			}
		}
		j.Result = fmt.Sprintf("/layout/workDirectories?directoryId=%d&path=%s", j.DirectoryID, url.QueryEscape(dir))
	} else {
		a, ok := libraries[j.Kind]
		if !ok {
			return errConflict
		}
		version, err := a.commit(ctx, j)
		pending := "已校验，资源库登记待重试"
		if err == nil && version != 0 {
			err = j.syncMountedFiles(ctx, s, version)
			pending = "已入库，挂载同步待重试，请检查私有存储配额"
		}
		if err != nil || version == 0 {
			j.Message = pending
			r.Remaining = 0
			if err = r.save(ctx); err != nil {
				return err
			}
			return errors.New(j.Message)
		}
		j.Result = fmt.Sprintf("/layout/%ss?versionId=%d", j.Kind, version)
	}
	return r.end(ctx, 0, "done", "文件校验通过，已交付")
}

func (r *Record) publish(ctx context.Context, s *filemanager.Scope, spec filemanager.TransferSpec) error {
	if r.Job.registeredSource() {
		grantGate.RLock()
		defer grantGate.RUnlock()
		if !grantValid(ctx, &r.Job) {
			return errSource
		}
	}
	if !r.Job.admitted() {
		return errState
	}
	if s.PublishTransfer(spec) != nil {
		return errConflict
	}
	return nil
}

func (r *Record) planAndVerify(ctx context.Context, s *filemanager.Scope, spec filemanager.TransferSpec, base string) error {
	if err := r.Job.plan(ctx); err != nil {
		return r.failure(ctx, err)
	}
	if err := r.checkCapacity(ctx); err != nil {
		return r.failure(ctx, err)
	}
	if base != "" {
		if err := s.StageLibraryBase(ctx, spec, base, len(r.Job.Files)); err != nil {
			return r.failure(ctx, errors.New("无法复制原版本，请核对文件和可用空间后重试"))
		}
	}
	if err := s.VerifyTransfer(ctx, spec); err != nil {
		if errors.Is(err, filemanager.ErrTransferContent) {
			cause := errors.New("文件摘要、目录或压缩包校验失败，请重新申请")
			if err = r.end(ctx, 0, "failed", cause.Error()); err != nil {
				return err
			}
			return cause
		}
		return r.failure(ctx, errors.New("校验暂时失败，请检查磁盘空间后重试"))
	}
	if verify := verifiers[r.Job.Kind]; verify != nil && !r.Job.publicAppend() {
		root, err := s.VerifiedDirectory(spec)
		if err != nil {
			return r.failure(ctx, errConflict)
		}
		err = verify(ctx, &r.Job, root)
		root.Close()
		if err != nil {
			if ctx.Err() != nil {
				return errState
			}
			cause := errors.New("资源文件不完整或格式校验失败，请核对文件后重新申请")
			if e := r.end(ctx, 0, "failed", cause.Error()); e != nil {
				return e
			}
			return cause
		}
	}
	if !r.Job.clientUpload() {
		if err := CheckSource(ctx, &r.Job); err != nil {
			return r.failure(ctx, err)
		}
	}
	if !r.Job.authorized(ctx) {
		return r.failure(ctx, errDenied)
	}
	if !r.Job.admitted() {
		if err := r.end(ctx, 0, "expired", "保留期限已过，请重新申请"); err != nil {
			return err
		}
		return errState
	}
	return nil
}
