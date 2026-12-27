package transfer

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
)

var ErrLegacyUpload = errors.New("请前往传输中心核对已批准的本地上传任务、目标路径和文件内容")

// A legacy client has no job ID. Bind the handle to exactly one approved
// manifest entry before accepting any bytes, even for administrators.
func legacyMatch(jobs []Job, owner, directory uint, name string) (Job, int, error) {
	var match Job
	var index int
	if owner == 0 || directory == 0 || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00") {
		return match, 0, ErrLegacyUpload
	}
	for _, j := range jobs {
		if j.OwnerID != owner || j.DirectoryID != directory || j.Kind != "workspace" || j.Source != "local" ||
			j.ApprovedBy == 0 || j.ID == 0 || (j.State != "waiting" && j.State != "running") ||
			(j.ExpiresAt != nil && !j.ExpiresAt.After(time.Now())) || (!j.Folder && len(j.Files) != 1) {
			continue
		}
		for i, f := range j.Files {
			target := j.Destination
			if j.Folder {
				target += "/" + f.Path
			}
			if name != target {
				continue
			}
			if match.ID != 0 {
				return Job{}, 0, ErrLegacyUpload
			}
			match, index = j, i
		}
	}
	if match.ID == 0 {
		return Job{}, 0, ErrLegacyUpload
	}
	return match, index, nil
}

type LegacyUpload struct {
	ctx          context.Context
	owner, id    uint
	index        int
	size, offset int64
	// SFTP dispatches pipelined writes concurrently, even for sequential scp.
	pending  map[int64][]byte
	buffered int
}

func OpenLegacy(ctx context.Context, owner, directory uint, name string) (*LegacyUpload, error) {
	var records []Record
	if err := global.GVA_DB.WithContext(ctx).Where("owner_id = ? AND state IN ?", owner, []string{"waiting", "running"}).Find(&records).Error; err != nil {
		return nil, ErrLegacyUpload
	}
	jobs := make([]Job, len(records))
	for i, r := range records {
		jobs[i] = r.Job
		jobs[i].ID = r.ID
	}
	j, i, err := legacyMatch(jobs, owner, directory, name)
	if err != nil {
		return nil, err
	}
	if j.State == "waiting" {
		if _, err = Action(ctx, owner, false, Request{ID: j.ID, Action: "start"}); err != nil {
			return nil, ErrLegacyUpload
		}
	}
	return &LegacyUpload{ctx: ctx, owner: owner, id: j.ID, index: i, size: j.Files[i].Size}, nil
}

func (u *LegacyUpload) Write(p []byte) (int, error) { return u.WriteAt(p, u.offset) }

// Caller serializes writes and close. Only a contiguous prefix is persisted.
// Bound both memory and packet count for clients sending sparse writes.
func (u *LegacyUpload) WriteAt(p []byte, off int64) (int, error) {
	if off < u.offset || off > u.size-int64(len(p)) || len(p) > ChunkSize {
		return 0, ErrLegacyUpload
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off > u.offset {
		if len(u.pending) >= 256 || len(p) > ChunkSize-u.buffered || u.pending[off] != nil {
			return 0, ErrLegacyUpload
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
		if _, err := Chunk(u.ctx, u.owner, u.id, u.index, u.offset, p); err != nil {
			return 0, errors.Join(ErrLegacyUpload, err)
		}
		u.offset += int64(len(p))
		p = u.pending[u.offset]
		delete(u.pending, u.offset)
		u.buffered -= len(p)
	}
	return n, nil
}

func (u *LegacyUpload) Finish() error {
	if u.offset != u.size || len(u.pending) != 0 {
		return ErrLegacyUpload
	}
	j, err := Get(u.ctx, u.owner, false, u.id)
	if err != nil || j.State != "running" || u.index >= len(j.Files) || j.Files[u.index].Received != u.size {
		return ErrLegacyUpload
	}
	if j.Received != j.Size {
		return nil
	} // Other folder entries are still staged.
	if _, err = Action(u.ctx, u.owner, false, Request{ID: u.id, Action: "finish"}); err != nil {
		return errors.Join(ErrLegacyUpload, err)
	}
	return nil
}

func (u *LegacyUpload) Size() int64 { return u.size }
