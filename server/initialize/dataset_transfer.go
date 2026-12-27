package initialize

import (
	"github.com/flipped-aurora/gin-vue-admin/server/service/datasetlibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
)

func init() {
	transfer.Register("dataset", datasetlibrary.Plan, datasetlibrary.Commit)
}
