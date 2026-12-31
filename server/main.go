package main

import (
	"context"
	"log"
	"os"

	"github.com/flipped-aurora/gin-vue-admin/server/core"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/initialize"
	portService "github.com/flipped-aurora/gin-vue-admin/server/plugin/portforward/service"
	nodeService "github.com/flipped-aurora/gin-vue-admin/server/service/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/service/datasetlibrary"
	instanceService "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modeldelivery"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/resourceadmin"
	appSystem "github.com/flipped-aurora/gin-vue-admin/server/service/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"

	_ "go.uber.org/automaxprocs"
	"go.uber.org/zap"
)

func main() {
	global.GVA_VP = core.Viper()
	initialize.OtherInit()
	global.GVA_LOG = core.Zap()
	zap.ReplaceGlobals(global.GVA_LOG)
	global.GVA_DB = initialize.Gorm()
	if global.GVA_DB == nil {
		log.Fatal("MedAI requires a configured database")
	}
	initialize.RegisterTables()

	if credentialsFile := os.Getenv("MEDAI_BOOTSTRAP_FILE"); credentialsFile != "" {
		if err := initialize.SeedMedAI(credentialsFile, initialize.Routers().Routes()); err != nil {
			log.Fatal(err)
		}
		return
	}

	if err := initialize.EnsureMedAIReadOnlyRoles(); err != nil {
		log.Fatal(err)
	}
	if err := instanceService.RegisterWorkDirectories(context.Background()); err != nil {
		global.GVA_LOG.Error("登记已有工作目录失败", zap.Error(err))
	}
	initialize.SetupHandlers()
	appSystem.LoadAll()
	nodeService.CheckAllNodeDockerStatus(context.Background())
	initialize.Timer()
	if err := portService.PortForward.SyncAllPortForwards(); err != nil {
		global.GVA_LOG.Error("同步端口转发规则失败", zap.Error(err))
	}
	initialize.InitJumpbox()
	go transfer.Run(context.Background())
	go datasetlibrary.RunPublications(context.Background())
	go modellibrary.RunPublications(context.Background(), global.GVA_DB, modeldelivery.WithPublicSpace)
	go modellibrary.RunCleanup(context.Background(), global.GVA_DB)
	go resourceadmin.Run(context.Background())
	core.RunServer()
}
