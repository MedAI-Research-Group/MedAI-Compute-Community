package initialize

import (
	"context"
	"fmt"
	"sync"
	"time"

	computeNodeSvc "github.com/flipped-aurora/gin-vue-admin/server/service/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/task"

	"github.com/gogf/gf/v2/os/gcron"
	"github.com/robfig/cron/v3"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"go.uber.org/zap"
)

var dashboardUpdates sync.Once

func Timer() {
	go func() {
		var option []cron.Option
		option = append(option, cron.WithSeconds())
		// 清理DB定时任务
		_, err := global.GVA_Timer.AddTaskByFunc("ClearDB", "@daily", func() {
			err := task.ClearTable(global.GVA_DB) // 定时任务方法定在task文件包中
			if err != nil {
				fmt.Println("timer error:", err)
			}
		}, "定时清理数据库【日志，黑名单】内容", option...)
		if err != nil {
			fmt.Println("add timer error:", err)
		}

		// 其他定时任务定在这里 参考上方使用方法

		//_, err := global.GVA_Timer.AddTaskByFunc("定时任务标识", "corn表达式", func() {
		//	具体执行内容...
		//  ......
		//}, option...)
		//if err != nil {
		//	fmt.Println("add timer error:", err)
		//}
	}()

	// Reconcile existing containers immediately, including legacy restart policies.
	reconcileContainers(context.Background())
	dashboardUpdates.Do(func() {
		if err := instance.RefreshDashboardGPUs(context.Background()); err != nil {
			global.GVA_LOG.Warn("初始化首页 GPU 分配状态失败", zap.Error(err))
		}
		go instance.RunDashboardUpdates(context.Background())
		go instance.RunHostGPUService(context.Background())
	})
	if instance.GPUChecksEnabled() {
		// A host reboot clears the verifier's volatile proofs. Give the collector
		// and watchdog time to publish their first samples before checking.
		time.AfterFunc(time.Minute, func() {
			if err := instance.CheckUnverifiedGPUs(context.Background()); err != nil {
				global.GVA_LOG.Warn("启动后 GPU 复验未全部完成", zap.Error(err))
			}
		})
		if _, err := gcron.AddSingleton(context.Background(), "0 */30 * * * *", func(ctx context.Context) {
			if err := instance.RunGPUChecks(ctx, time.Now); err != nil {
				global.GVA_LOG.Warn("自动逐卡复验未全部完成", zap.Error(err))
			}
		}, "gpu-verification"); err != nil {
			global.GVA_LOG.Error("自动逐卡复验注册失败", zap.Error(err))
		}
	}

	// 合并一个定时任务：每30秒执行一次，依次检查Docker状态和容器指标
	_, err := gcron.AddSingleton(context.Background(), "*/30 * * * * *", func(ctx context.Context) {
		// 先检查节点 Docker 状态，确保后续容器检查的依赖健康
		computeNodeSvc.CheckAllNodeDockerStatus(ctx)
		// 再检查容器状态与指标
		reconcileContainers(ctx)
	}, "system-health-check")
	if err != nil {
		global.GVA_LOG.Error("启动合并定时任务失败", zap.Error(err))
	} else {
		global.GVA_LOG.Info("合并定时任务已启动，每30秒执行一次")
	}
	for name, run := range map[string]func(context.Context) error{
		"gpu-queue":       instance.ProcessQueue,
		"gpu-grants":      instance.ProcessGPUGrants,
		"training-runs":   instance.ReconcileTraining,
		"shutdown-plans":  func(ctx context.Context) error { return instance.RunShutdownPlans(ctx, time.Now) },
		"notice-delivery": instance.DeliverNotices,
	} {
		if _, err := gcron.AddSingleton(context.Background(), "*/30 * * * * *", func(ctx context.Context) {
			if err := run(ctx); err != nil {
				global.GVA_LOG.Warn("算力后台任务异常", zap.String("job", name), zap.Error(err))
			}
		}, name); err != nil {
			global.GVA_LOG.Error("算力后台任务注册失败", zap.String("job", name), zap.Error(err))
		}
	}
	if err := instance.SyncLibraryProjects(context.Background()); err != nil {
		global.GVA_LOG.Warn("资源库项目上限同步未完成，写入时将重新核验", zap.Error(err))
	}
	collectStorage := func(ctx context.Context) {
		if err := instance.CollectStorageSnapshot(ctx, time.Now()); err != nil {
			global.GVA_LOG.Warn("采集存储快照失败", zap.Error(err))
		}
	}
	go collectStorage(context.Background())
	if _, err := gcron.AddSingleton(context.Background(), "0 */15 * * * *", collectStorage, "storage-snapshot"); err != nil {
		global.GVA_LOG.Error("启动存储快照任务失败", zap.Error(err))
	}
	go maintainWorkDirectories(context.Background())
	if _, err := gcron.AddSingleton(context.Background(), "*/30 * * * * *", maintainWorkDirectories, "work-directories"); err != nil {
		global.GVA_LOG.Error("启动工作目录定时任务失败", zap.Error(err))
	}
}

func reconcileContainers(ctx context.Context) {
	if err := instance.RecoverSwitches(ctx); err != nil {
		global.GVA_LOG.Warn("核对换卡交接失败", zap.Error(err))
	}
	instance.CheckAllContainerStatusAndMetrics(ctx)
	if err := instance.ReconcileGPURecalls(ctx); err != nil {
		global.GVA_LOG.Warn("核对显卡收回和预留失败", zap.Error(err))
	}
}

func maintainWorkDirectories(ctx context.Context) {
	instance.ProcessWorkDirectoryCopies()
	registerCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	if err := instance.RegisterWorkDirectories(registerCtx); err != nil {
		global.GVA_LOG.Warn("登记已有工作目录失败", zap.Error(err))
	}
	cancel()
	if err := instance.ScanWorkDirectoryUsage(ctx); err != nil {
		global.GVA_LOG.Warn("更新工作目录用量失败", zap.Error(err))
	}
}
