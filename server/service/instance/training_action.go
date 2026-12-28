package instance

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/audit"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"gorm.io/gorm"
)

func trainingOwner(ctx context.Context, db *gorm.DB, r *model.TrainingRun, recheck func(context.Context, *system.SysUser) error) bool {
	var u system.SysUser
	if r.OwnerID == 0 || db.First(&u, r.OwnerID).Error != nil {
		return false
	}
	// For a local administrator the database is authoritative. Linked
	// administrators must pass the same live grant checks as linked members.
	if (u.ExternalSub != nil || u.AuthorityId != system.MedAIAdminAuthority) && recheck(ctx, &u) != nil {
		return false
	}
	return u.CanUsePersonalTools() && u.UUID != uuid.Nil && u.UUID.String() == r.OwnerUUID && u.SessionVersion == r.SessionVersion
}

func trainingOwnerActive(ctx context.Context, db *gorm.DB, r *model.TrainingRun) bool {
	return trainingOwner(ctx, db, r, utils.ReconcileComputeGrant)
}

// Only a verified, otherwise empty container may be interrupted. In
// particular, unlike idle classification, even resident editors veto this.
func trainingQuiet(ctx context.Context, cli *engine.Client, info container.InspectResponse) bool {
	cmd := path.Base(info.Path)
	if !(cmd == "sleep" && slices.Equal(info.Args, []string{"infinity"}) || cmd == "tail" && slices.Equal(info.Args, []string{"-f", "/dev/null"})) {
		return false
	}
	top, err := cli.ContainerTop(ctx, info.ID, client.ContainerTopOptions{Arguments: []string{"-eo", "pid,ppid,comm"}})
	return err == nil && info.HostConfig != nil && onlyKeepalive(top.Processes, strconv.Itoa(info.State.Pid), cmd, value(info.HostConfig.Init))
}

// Caller holds provisionMu. Commit the claim before handing off to Docker.
// A crash beyond this point requires inspection, never an automatic replay.
func completeTraining(ctx context.Context, db *gorm.DB, inst *model.Instance, node *computenode.ComputeNode, cli *engine.Client, info container.InspectResponse, r *model.TrainingRun) error {
	skip := func(reason string) error { return finishTraining(db, r, "success", "已跳过："+reason) }
	if r.Action != "stop" && r.Action != "cpu" || r.StartedAt == nil {
		return skip("未确认动作或开始时间")
	}
	// Short jobs and timers share the shutdown worker. Only its confirmed
	// interrupt deadline takes precedence, never the training estimate.
	var plan model.ShutdownPlan
	if db.Where("instance_id = ? AND owner_id = ? AND run_key = ?", inst.ID, r.OwnerID, shutdownKey(*inst, node.ID, r.Boot)).Find(&plan).Error != nil {
		return skip("无法核实关机计划")
	}
	elapsed := db.NowFunc().Sub(plan.At)
	if plan.Status == "executing" || plan.Status == "pending" && plan.Interrupt && plan.Reminded && elapsed >= 0 && elapsed <= 2*time.Minute {
		return skip("本次运行的关机计划已到期，请查看计划执行结果")
	}
	var count int64
	if db.Model(&model.TrainingRun{}).Where("instance_id = ? AND id <> ? AND (finished_at IS NULL OR finished_at >= ?)", inst.ID, r.ID, r.StartedAt).Count(&count).Error != nil || count > 0 {
		return skip("有并行训练或其他批次状态不明")
	}
	if db.Model(&model.WorkDirectoryCopy{}).Where("source_id = ? AND status IN ?", r.DirectoryID, activeCopyStates).Count(&count).Error != nil || count > 0 {
		return skip("工作目录正在复制或状态不明")
	}
	lock := &snapshotLocks[r.OwnerID%uint(len(snapshotLocks))]
	if !lock.TryLock() {
		return skip("环境快照操作进行中")
	}
	defer lock.Unlock()
	expireSwitchPreviews()
	if _, held := switchPreviews[inst.ID]; held {
		return skip("有待确认的规格切换")
	}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if !trainingOwnerActive(check, db, r) {
		return skip("账号权限无法核实")
	}
	if _, err := PersonalRuntimeUser(check, inst, info); err != nil {
		return skip("工作目录或运行身份无法核实")
	}
	spec, err := storedInstanceSpec(db, *inst)
	if err != nil || spec.GpuCount != int64(len(inst.GPUDeviceIDs)) {
		return skip("设备分配无法核实")
	}
	if r.Action == "cpu" && spec.GpuCount == 0 {
		return skip("实例已经无卡")
	}
	state, devices, err := reconcileState(check, inst, node)
	if err != nil || state != "running" || !slices.Equal(devices, inst.GPUDeviceIDs) {
		return skip("运行状态或设备分配已变化")
	}
	if !trainingQuiet(check, cli, info) {
		return skip("存在其他进程或进程状态不明")
	}
	latest, err := cli.Inspect(check, r.Container)
	if err != nil || !runningTrainingContainer(latest, r.Container) || latest.State.StartedAt != r.Boot || !trainingDevicesMatch(r, inst, latest) {
		return skip("运行批次或设备分配已变化")
	}
	activityMu.Lock()
	if sessions[inst.ID] != 0 {
		activityMu.Unlock()
		return skip("仍有活动会话")
	}
	r.Claimed, r.Status = true, "success"
	err = db.Transaction(func(tx *gorm.DB) error {
		update := tx.Model(r).Where("claimed = ? AND finished_at IS NULL AND action = ? AND cancel_requested = ?", false, r.Action, false).Updates(map[string]any{"claimed": true, "status": "success"})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return errTraining
		}
		if r.Action == "stop" {
			return markStopping(tx, *inst)
		}
		return nil
	})
	activityMu.Unlock()
	if err != nil {
		return err
	}
	result := "已关机，保留工作目录"
	if r.Action == "cpu" {
		err = SwitchSpecLocked(context.WithValue(ctx, trainingSwitchKey{}, r), inst.ID, 0, true)
		result = "已转无卡，保留工作目录"
	} else {
		inst.ContainerStatus = ptr("stopping")
		err = finishContainerState(ctx, inst, node, "stop", "exited")
	}
	if err != nil {
		r.ActionFailed = true
		switch {
		case errors.Is(err, errSwitchBusy):
			result = "切换时检测到其他活动或无法核实进程，未继续转无卡，请检查原实例"
		case errors.Is(err, errSwitchChanged):
			result = "运行批次、授权或资源状态发生变化，无法确认已转无卡，请核对实例"
		case errors.Is(err, errSwitchRecovery):
			result = "无卡环境交接待核实，请联系管理员，勿手动启动旧容器"
		case r.Action == "cpu":
			result = "转无卡失败或结果未确认，未追加关机，请检查原环境及 GPU 分配"
		default:
			result = "关机结果未确认，请核对实例与 GPU 分配"
		}
	}
	return finishTraining(db, r, "success", result)
}

type trainingSwitchKey struct{}

// Candidate creation can be slow. A new editor, shell, boot or permission
// change during that interval vetoes stopping the source.
func checkTrainingSwitch(ctx context.Context, db *gorm.DB, cli *engine.Client, inst *model.Instance, r *model.TrainingRun) error {
	if r.InstanceID != inst.ID || value(inst.ContainerId) != r.Container || !trainingOwnerActive(ctx, db, r) {
		return errSwitchChanged
	}
	info, err := cli.Inspect(ctx, r.Container)
	if err != nil || !runningTrainingContainer(info, r.Container) || info.State.StartedAt != r.Boot || !trainingDevicesMatch(r, inst, info) || !trainingQuiet(ctx, cli, info) {
		return errSwitchBusy
	}
	activityMu.Lock()
	defer activityMu.Unlock()
	if sessions[inst.ID] != 0 {
		return errSwitchBusy
	}
	return nil
}

func recordTraining(db *gorm.DB, r *model.TrainingRun, result string) error {
	return audit.RecordSystemTx(db, system.ComputeEvent{Action: "training." + r.Action, OwnerID: r.OwnerID, InstanceID: r.InstanceID, Target: fmt.Sprintf("instance/%d", r.InstanceID), Policy: "training.v1", Reason: r.Status, Result: result})
}
