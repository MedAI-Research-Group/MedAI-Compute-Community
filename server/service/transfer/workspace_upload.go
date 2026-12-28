package transfer

import (
	"context"
	"errors"
	"io/fs"
	"path"

	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

var ErrUploadSpace = errors.New("工作目录可用空间不足，请清理文件或检查传输预留")

// Direct web and SFTP uploads have no manifest or review record. Only open
// the caller's own quota-enforced workspace, never a library or an admin scope.
type WorkspaceUpload struct {
	ctx              context.Context
	owner, directory uint
	name             string
	stage            *filemanager.PendingUpload
	limit, offset    int64
	pending          map[int64][]byte
	buffered         int
}

func OpenWorkspaceUpload(ctx context.Context, owner, directory uint, name string) (*WorkspaceUpload, error) {
	if owner == 0 || directory == 0 || name == "" || !sourcePathOK(name) {
		return nil, fs.ErrPermission
	}
	s, err := target(ctx, "workspace", owner, directory)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	free, _, err := available(ctx, "workspace", owner, 0)
	if err != nil {
		return nil, instance.ErrStorageQuota
	}
	stage, err := s.BeginUpload(name, true)
	if err != nil {
		return nil, err
	}
	return &WorkspaceUpload{ctx: ctx, owner: owner, directory: directory, name: name, stage: stage, limit: free}, nil
}

func (u *WorkspaceUpload) Size() int64 { return u.offset }

func (u *WorkspaceUpload) Write(p []byte) (int, error) { return u.WriteAt(p, u.offset) }

// SFTP dispatches pipelined writes concurrently. The caller serializes writes
// and close. Bound reordering and never publish a file with a gap.
func (u *WorkspaceUpload) WriteAt(p []byte, off int64) (int, error) {
	if off < u.offset || len(p) > ChunkSize {
		return 0, filemanager.ErrPath
	}
	if off > u.limit-int64(len(p)) {
		return 0, ErrUploadSpace
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off > u.offset {
		if len(u.pending) >= 256 || len(p) > ChunkSize-u.buffered || u.pending[off] != nil {
			return 0, filemanager.ErrPath
		}
		if u.pending == nil {
			u.pending = make(map[int64][]byte)
		}
		u.pending[off] = append([]byte(nil), p...)
		u.buffered += len(p)
		return len(p), nil
	}
	n := len(p)
	for p != nil {
		if _, err := u.stage.WriteAt(p, u.offset); err != nil {
			return 0, err
		}
		u.offset += int64(len(p))
		p = u.pending[u.offset]
		delete(u.pending, u.offset)
		u.buffered -= len(p)
	}
	return n, nil
}

// Finish must also run after a disconnect, write error or revoked session.
func (u *WorkspaceUpload) Finish(cause error) error {
	if cause == nil && len(u.pending) != 0 {
		cause = filemanager.ErrTransferContent
	}
	if cause == nil {
		s, err := target(u.ctx, "workspace", u.owner, u.directory)
		if err == nil {
			err = u.stage.CheckParent(s, path.Dir(u.name))
			s.Close()
		}
		cause = err
	}
	return errors.Join(cause, u.stage.Finish(cause == nil))
}
