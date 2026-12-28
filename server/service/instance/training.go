package instance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/training"
	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"gorm.io/gorm"
)

type TrainingChange struct {
	GPUChoices                                            []model.GPUChoice  `json:"gpuChoices,omitempty"`
	RetryOf                                               uint               `json:"retryOf,omitempty"`
	Confirmed                                             bool               `json:"confirmed,omitempty"`
	StartsAt                                              *time.Time         `json:"startsAt,omitempty"`
	EndsAt                                                *time.Time         `json:"endsAt,omitempty"`
	Waitlist                                              bool               `json:"waitlist,omitempty"`
	ShortJob                                              bool               `json:"shortJob,omitempty"`
	ConfirmShutdown                                       bool               `json:"confirmShutdown,omitempty"`
	AllowBorrow                                           bool               `json:"allowBorrow,omitempty"`
	AllowSwitch                                           bool               `json:",omitempty"`
	Parameters                                            map[string]float64 `json:"parameters,omitempty"`
	ID                                                    uint
	Op, Run, Action                                       string
	Key, Boot, Experiment, Project, Command, Notification string
	Cards, Minutes                                        int
}

var errTraining = errors.New("无法核实训练批次")

func TrainingHistory(ctx context.Context, owner, id uint, run string) (any, error) {
	db := global.GVA_DB.WithContext(ctx)
	var inst model.Instance
	if owner == 0 || id == 0 || db.Where("user_id = ?", owner).First(&inst, id).Error != nil {
		return nil, errTraining
	}
	var account system.SysUser
	if db.First(&account, owner).Error != nil || !account.ComputeAccessEnabled() {
		return nil, errTraining
	}
	q := ownedExperiments(db, account).Where("instance_id = ?", id)
	if run == "" {
		var rows []model.TrainingRun
		if err := q.Order("id DESC").Limit(100).Find(&rows).Error; err != nil {
			return nil, err
		}
		for i := range rows {
			if rows[i].Status == "queued" {
				if err := attachTrainingQueue(db, &rows[i]); err != nil {
					return nil, err
				}
			}
		}
		return trainingResults(db, owner, rows), nil
	}
	var row model.TrainingRun
	if q.Where("run = ?", run).First(&row).Error != nil || row.DirectoryID != value(inst.WorkDirectoryID) {
		return nil, errTraining
	}
	scope, err := OpenWorkDirectory(ctx, row.DirectoryID, owner, false)
	if err != nil {
		return nil, err
	}
	defer scope.Close()
	log, err := scope.Read("medai-"+row.Run+".log", "tail", false)
	if err != nil || log.Binary {
		return nil, errTraining
	}
	return log.Text, nil
}

func runningTrainingContainer(info container.InspectResponse, id string) bool {
	return id != "" && info.ID == id && info.State != nil && info.State.Running && info.State.Status == "running" && !info.State.Paused && !info.State.Restarting && info.State.StartedAt != "" && info.State.Pid > 0
}

func ChangeTraining(ctx context.Context, owner uint, c TrainingChange) error {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db := global.GVA_DB.WithContext(ctx)
	var inst model.Instance
	if owner == 0 || c.ID == 0 || db.Where("user_id = ?", owner).First(&inst, c.ID).Error != nil {
		return errTraining
	}
	if c.Action == "" {
		c.Action = "keep"
	}
	if c.Action != "keep" && c.Action != "stop" && c.Action != "cpu" {
		return errTraining
	}
	var r model.TrainingRun
	if c.Op == "register" && c.Run == "" {
		if err := prepareExperiment(&c); err != nil {
			return err
		}
		node, err := containerNode(ctx, &inst)
		if err != nil || value(inst.ContainerStatus) != "running" {
			return errTraining
		}
		cli, err := dockerService.CreateDockerClient(node)
		if err != nil {
			return errTraining
		}
		defer cli.Close()
		id := value(inst.ContainerId)
		info, err := cli.Inspect(ctx, id)
		if err != nil || !runningTrainingContainer(info, id) {
			return errTraining
		}
		if _, err := PersonalRuntimeUser(ctx, &inst, info); err != nil {
			return errTraining
		}
		var count int64
		if db.Model(&r).Where("instance_id = ? AND finished_at IS NULL", inst.ID).Count(&count).Error != nil || count >= 8 {
			return errTraining
		}
		var account system.SysUser
		if db.First(&account, owner).Error != nil || !account.CanUsePersonalTools() {
			return errTraining
		}
		r = model.TrainingRun{Run: uuid.NewString(), OwnerID: owner, OwnerUUID: account.UUID.String(), SessionVersion: account.SessionVersion, InstanceID: c.ID, NodeID: node.ID, DirectoryID: value(inst.WorkDirectoryID), Container: id, Boot: info.State.StartedAt, Status: "waiting", Action: c.Action}
		r.Experiment, r.Project, r.Metadata.Parameters = c.Experiment, "/data", c.Parameters
		r.OwnerSubject = value(account.ExternalSub)
		if err := captureResearch(ctx, db, &r); err != nil {
			return errTraining
		}
		if r.Experiment == "" {
			r.Experiment = "手工登记"
		}
		return db.Create(&r).Error
	}
	if db.Where("instance_id = ? AND owner_id = ? AND run = ? AND finished_at IS NULL", c.ID, owner, c.Run).First(&r).Error != nil || r.Claimed || !trainingOwnerActive(ctx, db, &r) {
		return errTraining
	}
	switch c.Op {
	case "plan":
		if r.CancelRequested || r.Status == "unknown" && c.Action != "keep" {
			return errTraining
		}
		r.Action = c.Action
	case "cancel":
		if r.Status == "queued" {
			return cancelQueuedTraining(db, &r)
		}
		if r.ExecID == "" {
			if r.Status != "waiting" || r.Submission != nil {
				return errTraining
			}
			return finishTraining(db, &r, "cancelled", "未启动，已撤销登记")
		}
		if !c.Confirmed {
			return errTraining
		}
		if r.CancelRequested {
			return nil
		}
		return requestTrainingCancel(ctx, db, &inst, &r)
	default:
		return errTraining
	}
	return db.Save(&r).Error
}

// ReconcileTraining also resumes after a restart. A missing exec or a lost
// node is never success. Never replay a launch or a claimed finish action.
func ReconcileTraining(ctx context.Context) error {
	db := global.GVA_DB.WithContext(ctx)
	var ids []uint
	if err := db.Model(&model.TrainingRun{}).Where("notified = ?", false).Order("id").Pluck("id", &ids).Error; err != nil {
		return err
	}
	var result error
	for _, id := range ids {
		if ctx.Err() != nil {
			return errors.Join(result, ctx.Err())
		}
		provisionMu.Lock()
		err := reconcileTrainingRun(ctx, id)
		provisionMu.Unlock()
		result = errors.Join(result, err)
	}
	return result
}

func reconcileTrainingRun(ctx context.Context, id uint) error {
	db := global.GVA_DB.WithContext(ctx)
	var r model.TrainingRun
	if err := db.First(&r, id).Error; err != nil || r.Notified {
		return err
	}
	if r.Status == "queued" {
		return nil // Only ProcessQueue can consume a deferred command.
	}
	if r.Claimed && r.FinishedAt == nil {
		r.ActionFailed = true
		if err := finishTraining(db, &r, r.Status, "动作结果未确认，请检查实例及资源分配，未重试"); err != nil {
			return err
		}
	}
	if r.FinishedAt == nil {
		if err := observeTraining(ctx, db, &r); err != nil {
			return err
		}
	}
	if r.FinishedAt == nil {
		return nil
	}
	var account system.SysUser
	if err := db.First(&account, r.OwnerID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return db.Model(&r).Update("notified", true).Error
		}
		return err
	}
	if !account.CanUsePersonalTools() || account.UUID.String() != r.OwnerUUID || account.SessionVersion != r.SessionVersion {
		// Never send private results to a replacement or revoked grant.
		return db.Model(&r).Update("notified", true).Error
	}
	action := map[string]string{
		"retained": "结束动作未变更资源", "skipped": "已跳过结束动作", "unverified": "结束动作未确认，请核对资源",
		"cpu": "已转无卡", "stop": "已关机",
	}
	msg := fmt.Sprintf("实例 #%d · 训练 #%d %s。%s。", r.InstanceID, r.ID, trainingLabels[r.Status], action[trainingActionOutcome(r)])
	// Only include fixed pre-launch diagnostics in the inbox. Other results
	// may contain private runtime details and require an authorized lookup.
	if r.Status == "interrupted" && r.StartedAt == nil {
		switch r.Result {
		case dispatchGrantChanged, dispatchKeyUnavailable, dispatchDataInvalid, dispatchCheckFailed, dispatchSwitchFailed:
			msg += r.Result + "。"
		default:
			msg += "请打开训练结果核对启动状态。"
		}
	}
	if err := notifyWithPreference(ctx, r.OwnerID, "training", r.Run, msg, r.Notification != "local", r.ID); err != nil {
		return err
	}
	return db.Model(&r).Update("notified", true).Error
}

func finishTraining(db *gorm.DB, r *model.TrainingRun, status, result string) error {
	now := time.Now()
	r.Status, r.Result, r.FinishedAt = status, result, &now
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(r).Error; err != nil {
			return err
		}
		outcome := "success"
		if status != "success" || r.ActionFailed {
			outcome = "failure"
		} else if r.Action != "keep" && !r.Claimed {
			outcome = "denied"
		}
		return recordTraining(tx, r, outcome)
	})
}

func observeTraining(ctx context.Context, db *gorm.DB, r *model.TrainingRun) error {
	check, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	unknown := func() error {
		return trainingObservation(db, r, "unknown", "container", "实例运行状态无法确认")
	}
	// The exec ID is committed before start. Without it a direct submission
	// cannot have started, even if the node is offline or the service was down
	// longer than the expiry period for manual registrations.
	if r.Submission != nil && r.Status == "starting" && r.ExecID == "" {
		return finishTraining(db, r, "interrupted", "启动前中断，未重试")
	}
	var inst model.Instance
	err := db.First(&inst, r.InstanceID).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err != nil || value(inst.UserId) != int64(r.OwnerID) || value(inst.NodeId) != int64(r.NodeID) || value(inst.WorkDirectoryID) != r.DirectoryID || value(inst.ContainerId) != r.Container {
		return finishTraining(db, r, "interrupted", "实例或工作目录已变化，未执行动作")
	}
	if r.ExecID == "" && r.Submission == nil && time.Since(r.CreatedAt) > time.Hour {
		return finishTraining(db, r, "cancelled", "登记已过期")
	}
	node, err := containerNode(check, &inst)
	if err != nil {
		return unknown()
	}
	cli, err := dockerService.CreateDockerClient(node)
	if err != nil {
		return unknown()
	}
	defer cli.Close()
	var info container.InspectResponse
	inspect := func() (bool, error) {
		current, err := cli.Inspect(check, r.Container)
		if err != nil || current.ID != r.Container || current.State == nil {
			return false, unknown()
		}
		if computeReleased(string(current.State.Status)) || current.State.StartedAt != "" && current.State.StartedAt != r.Boot {
			return false, finishTraining(db, r, "interrupted", "运行批次已结束，未执行动作")
		}
		if !runningTrainingContainer(current, r.Container) || value(inst.ContainerStatus) != "running" {
			return false, unknown()
		}
		if !trainingDevicesMatch(r, &inst, current) {
			return false, trainingObservation(db, r, "unknown", "devices", "设备分配无法核实")
		}
		info = current
		return true, nil
	}
	if ok, err := inspect(); !ok {
		return err
	}
	if r.ExecID == "" {
		if r.Submission != nil {
			return finishTraining(db, r, "interrupted", "启动前中断，未重试")
		}
		return launchTraining(check, db, cli, &inst, info, r)
	}
	exec, err := cli.ExecInspect(check, r.ExecID, client.ExecInspectOptions{})
	if err != nil || exec.ContainerID != r.Container || exec.ID != r.ExecID {
		return trainingObservation(db, r, "unknown", "receipt", "进程回执无法核实")
	}
	status := training.Outcome(exec.ExitCode, r.CancelRequested)
	if !exec.Running && status == "unknown" {
		return trainingObservation(db, r, "unknown", "exit", "启动或退出状态未确认")
	}
	// The daemon can restart the container while the exec reply is in flight.
	if ok, err := inspect(); !ok {
		return err
	}
	if r.Status == "unknown" {
		r.Action = "keep"
	}
	if r.StartedAt == nil {
		r.StartedAt = r.LaunchAttempt
	}
	if exec.Running {
		if r.CancelRequested {
			if !trainingOwnerActive(check, db, r) || signalTrainingCancel(check, r) != nil {
				return trainingObservation(db, r, "unknown", "cancel", "无法确认取消信号，请检查授权和工作目录")
			}
			return trainingObservation(db, r, "unknown", "cancel", "已请求取消，等待进程退出")
		}
		if r.Status == "running" {
			return nil
		}
		return trainingObservation(db, r, "running", "running", "已恢复跟踪，请核对结束动作")
	}
	if status == "cancelled" {
		return finishTraining(db, r, status, "成员确认取消，训练进程已退出，已保留实例和工作目录")
	}
	if status == "interrupted" {
		return finishTraining(db, r, status, "训练进程异常中断，请检查日志和已写入的检查点。已保留实例")
	}
	if status != "success" || r.Action == "keep" || r.CancelRequested {
		if status == "failed" {
			return finishTraining(db, r, status, "训练命令或执行器失败，请查看日志末尾的错误和退出码。已保留实例")
		}
		return finishTraining(db, r, status, "保留实例，未执行资源变更")
	}
	return completeTraining(ctx, db, &inst, node, cli, info, r)
}

func launchTraining(ctx context.Context, db *gorm.DB, cli *engine.Client, inst *model.Instance, info container.InspectResponse, r *model.TrainingRun) error {
	var dir model.WorkDirectory
	if db.First(&dir, r.DirectoryID).Error != nil || dir.IdleSince != nil || dir.NodeID != r.NodeID {
		return finishTraining(db, r, "interrupted", "工作目录无法核实")
	}
	scope, err := openAuthorizedWorkDirectory(dir, r.OwnerID, false)
	if err != nil {
		return finishTraining(db, r, "interrupted", "工作目录无法核实")
	}
	defer scope.Close()
	prefix := "medai-" + r.Run
	if marker, err := scope.Stat(prefix + ".start"); err != nil || !marker.Mode().IsRegular() {
		if r.Status != "waiting" {
			r.Status, r.Result = "waiting", "已恢复跟踪，请核对结束动作"
			return db.Save(r).Error
		}
		return nil
	}

	if !trainingOwnerActive(ctx, db, r) {
		return finishTraining(db, r, "interrupted", "账号授权无法核实")
	}
	// Manual registration bypasses submission preflight. Its supervisor writes
	// logs and events into the same project as checkpoints and exports.
	if RequireWorkspaceWrite(ctx, scope, false) != nil {
		return finishTraining(db, r, "interrupted", "无法核实工作目录硬配额，未启动训练")
	}
	user, err := PersonalRuntimeUser(ctx, inst, info)
	if err != nil {
		return finishTraining(db, r, "interrupted", "运行身份无法核实")
	}
	if _, err = CheckNetworkIsolation(ctx, cli, r.Container); err != nil {
		return finishTraining(db, r, "interrupted", "网络隔离未就绪")
	}
	if file, err := scope.Stat("train.sh"); err != nil || !file.Mode().IsRegular() {
		return finishTraining(db, r, "failed", "请先在工作目录准备 train.sh")
	}
	if probeImageID.MatchString(info.Image) {
		r.Image = info.Image
	}
	if err := CaptureTrainingMetadata(ctx, db, r, *inst, cli, user); err != nil {
		return finishTraining(db, r, "interrupted", "成员工作区无法核实")
	}
	r.LaunchDevices = append([]string{}, inst.GPUDeviceIDs...)
	return startTrainingExec(ctx, db, cli, r, user, prefix)
}

func startTrainingExec(ctx context.Context, db *gorm.DB, cli *engine.Client, r *model.TrainingRun, user, prefix string, args ...string) error {
	cmd := append([]string{"python3", "-I", "-S", "-c", training.Supervisor, prefix}, args...)
	exec, err := cli.ExecCreate(ctx, r.Container, client.ExecCreateOptions{User: user, WorkingDir: "/data", Cmd: cmd})
	if err != nil || exec.ID == "" {
		return finishTraining(db, r, "failed", "无法创建训练进程")
	}
	var request *model.GPURequest
	if d := trainingDispatchFrom(ctx); d != nil {
		request = d.request
	}
	if r.Submission != nil && (r.Cards == 2 || request != nil) && (!currentTrainingGrant(ctx, db, r) || trainingWindow(ctx, db, r, request, time.Now().UTC()) != nil) {
		return finishTraining(db, r, "interrupted", "启动授权或预约时段已变化，未执行命令，请核对实例")
	}
	now := time.Now()
	const unconfirmed = "启动未确认，已撤销自动动作"
	action := r.Action
	r.ExecID, r.LaunchAttempt, r.Status = exec.ID, &now, "unknown"
	r.Action, r.Result = "keep", unconfirmed
	// Only the caller that durably claimed this launch can send the start.
	claim := db.Model(r).Where("(exec_id = '' OR exec_id IS NULL) AND finished_at IS NULL AND cancel_requested = ?", false).
		Select("ExecID", "LaunchAttempt", "LaunchDevices", "Metadata", "Image", "Cards", "Status", "Action", "Result").Updates(r)
	if claim.Error != nil {
		return claim.Error
	}
	if claim.RowsAffected != 1 {
		return errTraining
	}
	if _, err = cli.ExecStart(ctx, exec.ID, client.ExecStartOptions{Detach: true}); err != nil {
		return nil
	}
	r.StartedAt, r.Status, r.Action, r.Result = &now, "running", action, ""
	ack := db.Model(r).Where("exec_id = ? AND status = ? AND result = ? AND finished_at IS NULL AND cancel_requested = ?", exec.ID, "unknown", unconfirmed, false).
		Select("StartedAt", "Status", "Action", "Result").Updates(r)
	if ack.Error != nil {
		return ack.Error
	}
	if ack.RowsAffected != 1 {
		return errTraining
	}
	return nil
}
