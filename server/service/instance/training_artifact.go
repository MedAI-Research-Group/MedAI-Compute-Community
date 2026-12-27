package instance

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/service/checkpoint"
)

// TrainingArtifact binds a download to the displayed model digest. No client
// path or current instance association participates in file selection.
func TrainingArtifact(ctx context.Context, owner uint, run, digest string) (io.ReadCloser, int64, error) {
	ids := []string{run}
	rows, err := exportRuns(ctx, owner, ids)
	if err != nil {
		return nil, 0, err
	}
	r := rows[0]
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
	current, err := exportRuns(ctx, owner, ids)
	if err != nil || current[0].DirectoryID != r.DirectoryID || current[0].BestIndex != r.BestIndex {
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
