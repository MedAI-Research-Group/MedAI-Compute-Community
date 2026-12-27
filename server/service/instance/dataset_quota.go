package instance

import (
	"context"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

// LibraryUsage uses the same project counters as the storage dashboard. This
// includes models, historical versions and allocated blocks in staging.
func LibraryUsage(ctx context.Context, visibility model.DatasetVisibility, owner uint) (storageUsage, error) {
	limits, err := storageLimits(global.GVA_DB.WithContext(ctx))
	if err != nil {
		return storageUsage{}, err
	}
	u := limits.usage(string(visibility), owner)
	u.measure(ctx, string(visibility), owner, nil)
	return u, nil
}
