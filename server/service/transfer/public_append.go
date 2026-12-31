package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"gorm.io/gorm"
)

// This operation is distinct from proposing a new public release. An owner
// cannot select a path, replace files, change metadata or publish a private
// version by supplying a different resource ID.
func (r *Request) publicAppend() bool {
	return r.Visibility == "public" && r.PublicRequest && r.BaseVersionID != 0 && r.ResourceID != "" &&
		(r.Kind == "dataset" || r.Kind == "model") && r.Source == "local" && r.Run == "" && !r.Extract && r.Confirmed && r.Reason != ""
}

type publicBase struct {
	dataset instance.DatasetVersion
	model   modellibrary.Version
	added   []modellibrary.File
}

func (j *Job) publicBase(db *gorm.DB) (publicBase, error) {
	var b publicBase
	id, err := strconv.ParseUint(j.ResourceID, 10, strconv.IntSize)
	if !j.publicAppend() || err != nil || id == 0 || len(j.Files) == 0 || j.OwnerID == 0 {
		return b, errDenied
	}
	var size int64
	var count int
	var digest, dest string
	switch j.Kind {
	case "dataset":
		var d instance.Dataset
		v := &b.dataset
		if db.Where("owner_id = 0 AND visibility = ? AND name = ?", "public", j.Name).First(&d, uint(id)).Error != nil ||
			db.Where("dataset_id = ? AND owner_id = 0 AND visibility = ?", d.ID, "public").First(v, j.BaseVersionID).Error != nil ||
			j.Version != fmt.Sprintf("v%d", v.Number) || v.InPlacePath == "" && len(v.Manifest) != v.FileCount {
			return b, errDenied
		}
		count, size, digest = v.FileCount, v.Size, v.Digest
		if v.StorageMove != "" || j.Storage != "" && j.Storage != v.Storage {
			return b, TargetError("存储位置已变化或正在移动，请刷新后重试")
		}
		j.Storage = v.Storage
		dest = filemanager.DatasetVersionDirectory(v.ID)
	case "model":
		var m modellibrary.Model
		v := &b.model
		if db.Where("owner_id = 0 AND visibility = ? AND name = ?", "public", j.Name).First(&m, uint(id)).Error != nil ||
			db.Where("model_id = ? AND version = ?", m.ID, j.Version).First(v, j.BaseVersionID).Error != nil ||
			v.Directory == "" || v.Directory != v.TaskKey {
			return b, errDenied
		}
		for _, f := range j.Files {
			b.added = append(b.added, modellibrary.File{Path: f.Path, Size: f.Size, SHA256: f.SHA256})
		}
		total, err := modellibrary.ValidateManifest(slices.Concat(v.Files, b.added))
		if err != nil || total-j.Size != v.Size {
			return b, TargetError("新增文件与模型原清单冲突或格式无效，请核对文件名和目录")
		}
		count, size = len(v.Files), v.Size
		digest = manifestDigest(v.Files)
		// The transfer receipt uses a canonical staging label even when the
		// actual catalog directory was created by a publication review.
		dest = fmt.Sprintf(".models/task-%d", v.ID)
	default:
		return b, errDenied
	}
	if count <= 0 || size < 0 || size > math.MaxInt64-j.Size || digest == "" {
		return b, errDenied
	}
	if j.ID != 0 && (j.BaseDigest != digest || j.BaseCount != count || j.BaseSize != size || j.Destination != dest) {
		return b, TargetError("公开资源已更新，请刷新资源库并重新申请")
	}
	j.BaseDigest, j.BaseCount, j.BaseSize, j.Destination = digest, count, size, dest
	return b, nil
}

func manifestDigest(v any) string {
	h := sha256.New()
	_ = json.NewEncoder(h).Encode(v)
	return fmt.Sprintf("%x", h.Sum(nil))
}

func (j *Job) planPublicAppend(ctx context.Context) error {
	db := global.GVA_DB.WithContext(ctx)
	b, err := j.publicBase(db)
	if err != nil {
		return err
	}
	// Pending proposals cannot block other members. Only one approved writer
	// may advance a given version at a time.
	var rows []Record
	if db.Select("summary").Where("pool IN ? AND id <> ? AND state IN ?", []string{"public", "ssd-public"}, j.ID, []string{"waiting", "running", "paused", "verifying", "failed"}).Find(&rows).Error != nil {
		return errStore
	}
	for _, row := range rows {
		var other Job
		if json.Unmarshal([]byte(row.Summary), &other) != nil {
			return errStore
		}
		if other.Kind == j.Kind && other.BaseVersionID == j.BaseVersionID && other.ExpiresAt != nil {
			return TargetError("该公开版本正在追加文件，请在任务结束后重试")
		}
	}
	s, err := filemanager.OpenDatasetStorage(instance.DatasetPublic, 0, false, j.Storage)
	if err != nil {
		return errConflict
	}
	defer s.Close()
	dst, err := s.PublicAppendRoot(b.dataset, b.model.Directory)
	if err != nil {
		return errConflict
	}
	defer dst.Close()
	if err = dst.CheckPublicAppend(ctx, j.Files, nil); err != nil {
		return TargetError("新增文件与已有文件或目录冲突，请改名后重试")
	}
	return nil
}

// Only the new payload is staged and verified. The database receipt and
// catalog increment commit together. Until then, a durable publishing job
// retains staging so a restart can recognize each already installed inode.
func (r *Record) finishPublicAppend(ctx context.Context, s *filemanager.Scope, spec filemanager.TransferSpec) error {
	j := &r.Job
	if j.ApprovedBy == 0 || j.ID == 0 || j.Source != "local" || !j.authorized(ctx) {
		return errDenied
	}
	if !r.Publishing {
		if !j.admitted() {
			return r.end(ctx, 0, "expired", "保留期限已过，请重新申请")
		}
		if err := r.planAndVerify(ctx, s, spec, ""); err != nil {
			return err
		}
	}
	payload, err := s.VerifiedDirectory(spec)
	if err != nil {
		return errConflict
	}
	defer payload.Close()
	err = filemanager.WithDatasetMutation(func() error {
		db := global.GVA_DB.WithContext(ctx)
		b, err := j.publicBase(db)
		if err != nil {
			return err
		}
		dst, err := s.PublicAppendRoot(b.dataset, b.model.Directory)
		if err != nil {
			return errConflict
		}
		defer dst.Close()
		if !r.Publishing {
			if b.model.ID != 0 && modellibrary.VerifyAddedIndices(ctx, payload, b.model.Files, b.added) != nil {
				return TargetError("新增权重索引缺少分片或格式错误，请检查文件")
			}
			if err = dst.CheckPublicAppend(ctx, j.Files, nil); err != nil {
				return errConflict
			}
			if !j.authorized(ctx) || !j.admitted() {
				return errDenied
			}
			r.Publishing = true
			if err = r.save(ctx); err != nil {
				return err
			}
		}
		disk, err := dst.LinkPublicAppend(ctx, payload, j.Files)
		if err != nil {
			return err
		}
		done := *r
		done.Job.Result = fmt.Sprintf("/layout/%ss?versionId=%d", j.Kind, j.BaseVersionID)
		done.Job.transition(0, "done", "新增文件已校验，已同步到该公开版本的挂载目录")
		done.Job.Reserved, done.Job.ExpiresAt, done.Remaining, done.Cleanup, done.Publishing = 0, nil, 0, true, false
		done.State = done.Job.State
		if done.Summary, err = summaryFor(done.Job); err != nil {
			return errStore
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			if err := b.update(tx, j, disk); err != nil {
				return err
			}
			result := tx.Model(&done).Where("state = ? AND publishing = ?", "verifying", true).Select("*").Updates(&done)
			if result.Error != nil || result.RowsAffected != 1 {
				return errStore
			}
			return nil
		})
		if err == nil {
			*r = done
		}
		return err
	})
	if err != nil {
		if r.Publishing {
			return err
		}
		var msg TargetError
		if errors.As(err, &msg) {
			return r.end(ctx, 0, "failed", msg.Error())
		}
		return r.failure(ctx, errConflict)
	}
	if r.cleanup(ctx) != nil {
		notifyWorker()
	}
	return nil
}

func (b *publicBase) update(tx *gorm.DB, j *Job, disk uint64) error {
	var res *gorm.DB
	if b.dataset.ID != 0 {
		v := &b.dataset
		added := make([]instance.DatasetFile, len(j.Files))
		for i, f := range j.Files {
			added[i] = instance.DatasetFile{Path: f.Path, Size: f.Size, SHA256: f.SHA256}
		}
		v.Size += j.Size
		v.FileCount += len(added)
		v.ReadyAt = time.Now().UTC()
		if v.InPlacePath != "" {
			// The upstream inventory stays on disk. Retain the exact delta in the
			// completed job and chain its digest without crawling the original tree.
			v.Digest = manifestDigest([]any{v.Digest, added})
			v.InPlaceDiskBytes += disk
		} else {
			v.Manifest = append(v.Manifest, added...)
			slices.SortFunc(v.Manifest, func(a, b instance.DatasetFile) int { return strings.Compare(a.Path, b.Path) })
			v.Digest = manifestDigest(v.Manifest)
		}
		res = tx.Model(v).Where("digest = ? AND file_count = ?", j.BaseDigest, j.BaseCount).Select("Size", "FileCount", "ReadyAt", "Digest", "Manifest", "InPlaceDiskBytes").Updates(v)
	} else {
		v := &b.model
		v.Size += j.Size
		v.Files = append(v.Files, b.added...)
		v.ReadyAt = time.Now().UTC()
		res = tx.Model(v).Where("size = ?", j.BaseSize).Select("Size", "Files", "ReadyAt").Updates(v)
	}
	if res.Error != nil || res.RowsAffected != 1 {
		return errStore
	}
	return nil
}
