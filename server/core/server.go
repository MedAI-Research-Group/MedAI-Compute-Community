package core

import (
	"context"
	"fmt"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/initialize"
	"github.com/flipped-aurora/gin-vue-admin/server/service/hostmetrics"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"go.uber.org/zap"
)

func RunServer() {
	if err := instance.StartTools(); err != nil {
		global.GVA_LOG.Error("无法启用独立工具入口", zap.Error(err))
	}
	if err := hostmetrics.Start(context.Background(), global.GVA_CONFIG.Jumpbox.ServerIp, global.GVA_LOG); err != nil {
		global.GVA_LOG.Fatal("启动主机指标采集失败", zap.Error(err))
	}
	address := fmt.Sprintf("127.0.0.1:%d", global.GVA_CONFIG.System.Addr)
	global.GVA_LOG.Info("MedAI 算力平台", zap.String("address", address))
	initServer(address, initialize.Routers(), 10*time.Minute, 10*time.Minute)
}

