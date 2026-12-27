package instance

import (
	"context"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
)

type libraryUsage struct {
	storageUsage
	ModelUsed   uint64
	DatasetUsed uint64
}

// Registered file sizes include historical versions. The shared quota still
// measures allocated disk blocks, including staging and unregistered files.
func LibraryUsage(ctx context.Context, visibility model.DatasetVisibility, owner uint) (libraryUsage, error) {
	db := global.GVA_DB.WithContext(ctx)
	limits, err := storageLimits(db)
	if err != nil {
		return libraryUsage{}, err
	}
	u := libraryUsage{storageUsage: limits.usage(string(visibility), owner)}
	const scope = "visibility = ? AND owner_id = ?"
	models := db.Model(&modellibrary.Model{}).Select("id").Where(scope, visibility, owner)
	if err := db.Model(&modellibrary.Version{}).Where("model_id IN (?)", models).
		Select("COALESCE(SUM(size), 0)").Scan(&u.ModelUsed).Error; err != nil {
		return libraryUsage{}, err
	}
	datasets := db.Model(&model.Dataset{}).Select("id").Where(scope, visibility, owner)
	if err := db.Model(&model.DatasetVersion{}).Where(scope, visibility, owner).
		Where("dataset_id IN (?)", datasets).Select("COALESCE(SUM(size), 0)").Scan(&u.DatasetUsed).Error; err != nil {
		return libraryUsage{}, err
	}
	u.measure(ctx, string(visibility), owner, nil)
	return u, nil
}
