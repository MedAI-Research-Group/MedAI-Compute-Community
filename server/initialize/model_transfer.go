package initialize

import (
	"github.com/flipped-aurora/gin-vue-admin/server/service/modeldelivery"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
)

func init() {
	transfer.Register("model", modeldelivery.Plan, modeldelivery.Commit)
	transfer.RegisterVerifier("model", modeldelivery.Verify)
}
