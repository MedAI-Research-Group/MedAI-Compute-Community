package transfer

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
)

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
	if owner == 0 || j.State != "running" || !r.approved() || (j.Source == "local") != local || !j.authorized(ctx) {
		return 0, errDenied
	}
	if len(b) == 0 || len(b) > ChunkSize || index < 0 || index >= len(j.Files) {
		return 0, errInvalid
	}
	f := &j.Files[index]
	n := int64(len(b))
	if offset < 0 || offset > f.Received || offset > f.Size-n {
		return 0, errors.New("分片不连续或超出申请范围")
	}
	if !local && (j.Source == "server" || j.Source == "remote") && !grantValid(ctx, j) {
		return 0, errSource
	}
	if err = r.checkCapacity(ctx); err != nil {
		return 0, r.failure(ctx, err)
	}
	s, err := r.open(ctx)
	if err != nil {
		return 0, r.failure(ctx, err)
	}
	defer s.Close()
	if err = s.WriteTransfer(ctx, specFor(&r), index, offset, b); err != nil {
		if errors.Is(err, filemanager.ErrTransferContent) {
			return 0, errors.New("分片与已确认的内容不一致")
		}
		return 0, r.failure(ctx, errors.New("暂存写入失败，请检查可用空间后重试"))
	}
	if end := offset + n; end > f.Received {
		j.Received += end - f.Received
		f.Received = end
		r.Remaining = max(0, j.Reserved-j.Received)
		if err = r.save(ctx); err != nil {
			return 0, err
		}
	}
	return f.Received, nil
}

func (r *Record) failure(ctx context.Context, cause error) error {
	if ctx.Err() != nil {
		return cause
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
		return err
	}
	defer s.Close()
	spec := specFor(r)
	published, err := s.TransferPublished(spec)
	if err != nil {
		return errConflict
	}
	if !published {
		if !r.approved() {
			return r.end(ctx, 0, "expired", "保留期限已过，请重新申请")
		}
		if err = r.planAndVerify(ctx, s, spec); err != nil {
			return err
		}
		// After rename the receipt, not the presence of a destination alone,
		// identifies the completed handoff across a crash or a lost response.
		if err = s.PublishTransfer(spec); err != nil {
			if ok, check := s.TransferPublished(spec); check != nil {
				return errConflict
			} else if !ok {
				return r.failure(ctx, errConflict)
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
		if err != nil || version == 0 {
			j.Message = "已校验，资源库登记待重试"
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

func (r *Record) planAndVerify(ctx context.Context, s *filemanager.Scope, spec filemanager.TransferSpec) error {
	if err := r.Job.plan(ctx); err != nil {
		return r.failure(ctx, err)
	}
	if err := r.checkCapacity(ctx); err != nil {
		return r.failure(ctx, err)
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
	if r.Job.Source != "local" {
		if err := CheckSource(ctx, &r.Job); err != nil {
			return r.failure(ctx, err)
		}
	}
	if !r.Job.authorized(ctx) {
		return r.failure(ctx, errDenied)
	}
	if time.Now().After(*r.Job.ExpiresAt) {
		return r.failure(ctx, errState)
	}
	return nil
}
