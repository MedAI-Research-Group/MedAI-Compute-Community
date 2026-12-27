package instance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/service/checkpoint"
)

// TransferArtifactIndex binds all selection metadata, including the step and
// metric, even if two selections happen to have identical model bytes.
func TransferArtifactIndex(ctx context.Context, owner, directory uint, run, digest string) (checkpoint.Index, string, error) {
	rows, err := exportRuns(ctx, owner, []string{run})
	var b checkpoint.Index
	if err != nil || rows[0].DirectoryID != directory {
		return b, "", errTraining
	}
	raw := []byte(rows[0].BestIndex)
	if json.Unmarshal(raw, &b) != nil || b.Run != run || b.SHA256 != digest || len(digest) != 64 || b.Size <= 0 || path.Base(b.Path) != b.Path || !strings.HasSuffix(b.Path, ".safetensors") {
		return checkpoint.Index{}, "", errTraining
	}
	hash := sha256.Sum256(raw)
	return b, hex.EncodeToString(hash[:]), nil
}
