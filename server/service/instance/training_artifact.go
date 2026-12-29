package instance

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/checkpoint"
	"github.com/google/uuid"
)

// Older model transfers still refer to checkpoints stored in retained work directories.
func artifactRun(ctx context.Context, owner uint, run string) (model.TrainingRun, error) {
	var row model.TrainingRun
	id, err := uuid.Parse(run)
	if owner == 0 || err != nil || id.String() != run {
		return row, errTraining
	}
	db := global.GVA_DB.WithContext(ctx)
	var user system.SysUser
	if db.First(&user, owner).Error != nil || !user.CanUsePersonalTools() ||
		ownedExperiments(db, user).Where("run = ?", run).First(&row).Error != nil || row.DirectoryID == 0 {
		return model.TrainingRun{}, errTraining
	}
	scope, err := OpenWorkDirectory(ctx, row.DirectoryID, owner, false)
	if err != nil {
		return model.TrainingRun{}, errTraining
	}
	scope.Close()
	return row, nil
}

// TrainingArtifact binds a download to the displayed model digest. No client
// path or current instance association participates in file selection.
func TrainingArtifact(ctx context.Context, owner uint, run, digest string) (io.ReadCloser, int64, error) {
	r, err := artifactRun(ctx, owner, run)
	if err != nil {
		return nil, 0, err
	}
	var b checkpoint.Index
	if json.Unmarshal([]byte(r.BestIndex), &b) != nil || b.Run != run || b.SHA256 != digest || len(digest) != 64 || b.Size <= 0 || path.Base(b.Path) != b.Path || !strings.HasSuffix(b.Path, ".safetensors") {
		return nil, 0, errTraining
	}
	scope, err := OpenWorkDirectory(ctx, r.DirectoryID, owner, false)
	if err != nil {
		return nil, 0, err
	}
	defer scope.Close()
	f, entry, err := scope.Raw(b.Path)
	if err != nil {
		return nil, 0, errTraining
	}
	if entry.Size != b.Size {
		f.Close()
		return nil, 0, errTraining
	}
	reader, err := checkpoint.Download(ctx, f, b)
	if err != nil {
		f.Close()
		return nil, 0, errTraining
	}
	// Verification of a large checkpoint can take time. Recheck authorization,
	// the active index and the file still named by the directory.
	current, err := artifactRun(ctx, owner, run)
	if err != nil || current.DirectoryID != r.DirectoryID || current.BestIndex != r.BestIndex {
		f.Close()
		return nil, 0, errTraining
	}
	fresh, err := OpenWorkDirectory(ctx, r.DirectoryID, owner, false)
	if err != nil {
		f.Close()
		return nil, 0, errTraining
	}
	defer fresh.Close()
	now, _, err := fresh.Raw(b.Path)
	if err != nil {
		f.Close()
		return nil, 0, errTraining
	}
	defer now.Close()
	before, e1 := f.Stat()
	after, e2 := now.Stat()
	if e1 != nil || e2 != nil || !os.SameFile(before, after) || after.Size() != b.Size {
		f.Close()
		return nil, 0, errTraining
	}
	return struct {
		io.Reader
		io.Closer
	}{reader, f}, b.Size, nil
}
