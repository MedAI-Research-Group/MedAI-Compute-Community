package instance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/checkpoint"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/series"
	"github.com/google/uuid"
)

type BestResult struct {
	IndexHash   string                `json:"indexHash,omitempty"`
	DirectoryID uint                  `json:"directoryId"`
	Run         string                `json:"run"`
	Best        *checkpoint.Index     `json:"best"`
	Candidate   *checkpoint.Selection `json:"candidate,omitempty"`
	Verified    bool                  `json:"verified"`
	Duplicates  bool                  `json:"duplicates"`
	Warning     string                `json:"warning,omitempty"`
}

type checkpointStore struct {
	ctx   context.Context
	owner uint
	scope *filemanager.Scope
}

func (s checkpointStore) Open(name string) (io.ReadCloser, int64, error) {
	f, entry, err := s.scope.Raw(name)
	return f, entry.Size, err
}

func (s checkpointStore) Publish(name string, write func(io.Writer) error) error {
	if PrepareStorageWrite(s.ctx, s.scope, "workspace", s.owner, false) != nil {
		return checkpoint.ErrStorage
	}
	var copyErr error
	_, err := s.scope.Upload("", name, func(w io.Writer) error {
		copyErr = write(w)
		return copyErr
	})
	if copyErr != nil {
		return copyErr
	}
	if err != nil {
		return checkpoint.ErrStorage
	}
	return nil
}

func completeEvents(ctx context.Context, r model.TrainingRun) ([]series.Point, bool, error) {
	if r.StartedAt == nil {
		return nil, false, errors.New("尚无已确认的启动时间")
	}
	var duplicates bool
	var points []series.Point
	var positions []eventPosition
	for i := 0; i < 128; i++ {
		var page SeriesPage
		page.readEvents(ctx, r, positions)
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		if page.Reset {
			return nil, duplicates, errors.New("事件文件已替换，请重试")
		}
		if len(page.Warnings) > 0 {
			return nil, duplicates, errors.New(strings.Join(page.Warnings, "，"))
		}
		duplicates = duplicates || page.duplicates
		points = append(points, page.Points...)
		if len(points) > 500000 {
			break
		}
		if !page.More {
			merged := series.Merge(points)
			duplicates = duplicates || len(merged) != len(points)
			return merged, duplicates, nil
		}
		positions = page.positions
	}
	return nil, duplicates, errors.New("事件过多，未读完全部样本，请归档后重试")
}

func bestCandidate(ctx context.Context, r model.TrainingRun, rule checkpoint.Rule, out *BestResult) error {
	points, duplicates, err := completeEvents(ctx, r)
	out.Duplicates = duplicates
	if err != nil {
		return err
	}
	selected, err := checkpoint.Select(rule, points)
	if err == nil {
		out.Candidate = &selected
	}
	return err
}

// TrainingBest reauthorizes retained directories even for read-only verification.
// A nil rule never publishes or requires free quota.
func TrainingBest(ctx context.Context, owner uint, run string, rule *checkpoint.Rule) (BestResult, error) {
	out := BestResult{Run: run}
	db := global.GVA_DB.WithContext(ctx)
	var user system.SysUser
	var r model.TrainingRun
	id, err := uuid.Parse(run)
	if err != nil || id.String() != run || owner == 0 || db.First(&user, owner).Error != nil || !user.ComputeAccessEnabled() || user.ComputeRole != "member" ||
		ownedExperiments(db, user).Where("run = ?", run).First(&r).Error != nil || r.DirectoryID == 0 {
		return BestResult{}, errTraining
	}
	scope, err := OpenWorkDirectory(ctx, r.DirectoryID, owner, false)
	if err != nil {
		return BestResult{}, errTraining
	}
	defer scope.Close()
	out.DirectoryID = r.DirectoryID
	store := checkpointStore{ctx, owner, scope}
	if r.BestIndex != "" {
		hash := sha256.Sum256([]byte(r.BestIndex))
		out.IndexHash = hex.EncodeToString(hash[:])
		var old checkpoint.Index
		if json.Unmarshal([]byte(r.BestIndex), &old) != nil || old.Run != run {
			return BestResult{}, errTraining
		}
		out.Best = &old
	}
	if rule != nil {
		err = bestCandidate(ctx, r, *rule, &out)
		if err == nil {
			var next *checkpoint.Index
			next, err = checkpoint.Save(ctx, store, run, *out.Candidate, out.Best)
			if err == nil {
				// Compare-and-swap after the staged copy and independent readback.
				// Keep unindexed files on conflicts: workspace names are member-writable.
				data, e := json.Marshal(next)
				if e != nil {
					return BestResult{}, e
				}
				fresh, e := OpenWorkDirectory(ctx, r.DirectoryID, owner, false)
				if e != nil {
					return BestResult{}, errTraining
				}
				fresh.Close()
				update := db.Table(db.NamingStrategy.TableName("TrainingRun")).
					Where("id = ? AND owner_id = ? AND directory_id = ? AND COALESCE(best_index, '') = ?", r.ID, owner, r.DirectoryID, r.BestIndex).
					UpdateColumn("best_index", string(data))
				if update.Error != nil || update.RowsAffected != 1 {
					return BestResult{}, errTraining
				}
				out.Best = next
				hash := sha256.Sum256(data)
				out.IndexHash = hex.EncodeToString(hash[:])
				out.Verified = true
				return out, nil
			}
		}
		out.Warning = err.Error()
		if errors.Is(err, checkpoint.ErrDuplicate) {
			out.Verified = true
			return out, nil
		}
	}
	if out.Best != nil {
		if e := checkpoint.Verify(ctx, store, *out.Best); e == nil {
			out.Verified = true
		} else {
			out.Warning = strings.TrimSpace(out.Warning + " 原副本复核失败：" + e.Error())
		}
	}
	return out, ctx.Err()
}
