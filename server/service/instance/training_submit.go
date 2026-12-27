package instance

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	registry "github.com/flipped-aurora/gin-vue-admin/server/service/imageregistry"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type TrainingPreview struct {
	Cards int64            `json:"cards,omitempty"`
	Dual  *DualTrainingGap `json:"dual,omitempty"`

	Queue       bool     `json:"queue,omitempty"`
	Experiments []string `json:"experiments"`
	Boot        string   `json:"boot"`
	Image       string   `json:"image"`
	CPU         int64    `json:"cpu"`
	Memory      int64    `json:"memory"`
	GPULimit    int64    `json:"gpuLimit"`
	Storage     int64    `json:"storage"`
	Mounts      []string `json:"mounts"`
	Feishu      bool     `json:"feishu"`
	Blocked     string   `json:"blocked"`

	ShutdownAt *time.Time `json:"shutdownAt,omitempty"`
	Interrupt  bool       `json:"interrupt,omitempty"`
}

var submissionKey = regexp.MustCompile("^[0-9a-f]{32}$")

func PreviewTraining(ctx context.Context, owner, id uint) (TrainingPreview, error) {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r := model.TrainingRun{OwnerID: owner, InstanceID: id, Project: "/data"}
	var p TrainingPreview
	err := checkSubmission(ctx, &r, &p, nil)
	if errors.Is(err, errTraining) {
		return TrainingPreview{}, err
	}
	if err != nil {
		p.Blocked = err.Error()
	}
	var account system.SysUser
	db := global.GVA_DB.WithContext(ctx)
	if db.First(&account, owner).Error == nil {
		ownedExperiments(db, account).Where("experiment <> ''").Distinct("experiment").Order("experiment").Pluck("experiment", &p.Experiments)
	}
	return p, nil
}

func SubmitTraining(ctx context.Context, owner uint, c TrainingChange) (model.TrainingRun, error) {
	if c.Action == "" {
		c.Action = "cpu"
	}
	var r model.TrainingRun
	if err := prepareExperiment(&c); err != nil {
		return r, err
	}
	if c.ShortJob != c.ConfirmShutdown || c.ShortJob && (c.StartsAt != nil || c.EndsAt == nil) {
		return r, errors.New("短任务请单独确认到点关机及中断风险")
	}
	if c.Waitlist && c.StartsAt == nil || !c.ShortJob && (c.StartsAt == nil) != (c.EndsAt == nil) {
		return r, errors.New("请核对预约时段")
	}
	if owner == 0 || c.ID == 0 || c.Run != "" || c.Op != "submit" || !submissionKey.MatchString(c.Key) || c.Boot == "" || (c.Cards != 1 && c.Cards != 2) || c.Minutes < 1 || c.Minutes > 525600 ||
		!slices.Contains([]string{"keep", "stop", "cpu"}, c.Action) || !slices.Contains([]string{"local", "feishu"}, c.Notification) ||
		strings.TrimSpace(c.Experiment) == "" || utf8.RuneCountInString(c.Experiment) > 128 || strings.TrimSpace(c.Command) == "" || len(c.Command) > 4096 ||
		strings.ContainsRune(c.Command+c.Project+c.Experiment, 0) || len(c.Project) > 1024 || strings.Contains(c.Project, "\\") || path.Clean(c.Project) != c.Project || (c.Project != "/data" && !strings.HasPrefix(c.Project, "/data/")) {
		return r, errors.New("请核对训练参数，项目目录须为 /data 或其中的真实目录")
	}
	provisionMu.Lock()
	defer provisionMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	db := global.GVA_DB.WithContext(ctx)
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%s", owner, c.Key))))
	payload, _ := json.Marshal(c)
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	err := db.Where("submission = ? AND owner_id = ?", key, owner).First(&r).Error
	if err == nil {
		var account system.SysUser
		if r.RequestHash != digest || db.First(&account, owner).Error != nil || account.UUID.String() != r.OwnerUUID || !account.ComputeAccessEnabled() || account.ComputeRole != "member" {
			return model.TrainingRun{}, errTraining
		}
		if r.Status == "queued" {
			err = attachTrainingQueue(db, &r)
			return r, err
		}
		return r, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return r, errTraining
	}
	if c.RetryOf != 0 {
		if err := validateTrainingRetry(db, owner, c); err != nil {
			return r, err
		}
	}
	r = model.TrainingRun{OwnerID: owner, InstanceID: c.ID, Run: uuid.NewString(), Submission: &key, RequestHash: digest, Experiment: c.Experiment, Project: c.Project, Minutes: c.Minutes, Cards: c.Cards, Action: c.Action, Notification: c.Notification, Status: "starting"}
	r.RetryOf, r.SubmittedAction, r.CommandDigest = c.RetryOf, c.Action, trainingCommandDigest(r.Run, c.Command)
	p := TrainingPreview{}
	if err = checkSubmission(ctx, &r, &p, nil); err != nil {
		return r, err
	}
	if p.Boot != c.Boot {
		return r, errors.New("实例批次已变化，请刷新并重新确认")
	}
	r.Metadata.Parameters = c.Parameters
	if err := captureResearch(ctx, db, &r); err != nil {
		return r, errTraining
	}
	if p.Queue {
		return enqueueTraining(ctx, db, r, c)
	}
	if c.StartsAt != nil || c.EndsAt != nil {
		return r, errors.New("预约和短任务请从无卡开发环境提交")
	}
	if db.Create(&r).Error != nil {
		return r, errTraining
	}
	// Never persist command text. A crash before the exec ID commits is
	// recoverable as interrupted, and no reconciler can replay this submission.
	var attempted bool
	err = checkSubmission(ctx, &r, &TrainingPreview{}, func(cli *engine.Client, user string) error {
		attempted = true
		return startTrainingExec(ctx, db, cli, &r, user, "medai-"+r.Run, strings.TrimPrefix(strings.TrimPrefix(r.Project, "/data"), "/"), c.Command)
	})
	if err != nil && !attempted {
		err = finishTraining(db, &r, "interrupted", "启动前复核未通过，已保留实例。"+err.Error())
	}
	if err != nil {
		return r, errTraining
	}
	return r, nil
}

func trainingCommandDigest(run, command string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(run+"\x00"+command)))
}

// A retry gets a new key, boot consent and admission checks. Only the
// original configuration and a parent reference cross the run boundary.
func validateTrainingRetry(db *gorm.DB, owner uint, c TrainingChange) error {
	var account system.SysUser
	var inst model.Instance
	var source model.TrainingRun
	if db.First(&account, owner).Error != nil || !account.ComputeAccessEnabled() || account.ComputeRole != "member" ||
		db.Where("user_id = ?", owner).First(&inst, c.ID).Error != nil ||
		ownedExperiments(db, account).Where("instance_id = ? AND finished_at IS NOT NULL AND submission IS NOT NULL", c.ID).First(&source, c.RetryOf).Error != nil ||
		source.DirectoryID == 0 || source.DirectoryID != value(inst.WorkDirectoryID) {
		return errTraining
	}
	if source.CommandDigest != trainingCommandDigest(source.Run, c.Command) || source.SubmittedAction != c.Action ||
		source.Experiment != c.Experiment || source.Project != c.Project || source.Cards != c.Cards ||
		source.Minutes != c.Minutes || source.Notification != c.Notification || !maps.Equal(source.Metadata.Parameters, c.Parameters) {
		return errors.New("请按原配置和原命令重试，修改配置请新建训练")
	}
	return nil
}

// Called under provisionMu for preview, admission and again just before exec.
func checkSubmission(ctx context.Context, r *model.TrainingRun, p *TrainingPreview, launch func(*engine.Client, string) error) error {
	db := global.GVA_DB.WithContext(ctx)
	var inst model.Instance
	var account system.SysUser
	if r.OwnerID == 0 || r.InstanceID == 0 || db.Where("user_id = ?", r.OwnerID).First(&inst, r.InstanceID).Error != nil || db.First(&account, r.OwnerID).Error != nil || !account.ComputeAccessEnabled() {
		return errTraining
	}
	if r.ID == 0 {
		r.OwnerSubject = value(account.ExternalSub)
		r.OwnerUUID = account.UUID.String()
		r.SessionVersion = account.SessionVersion
	}
	if !trainingMember(ctx, db, r) {
		return errTraining
	}
	if value(inst.ContainerStatus) != "running" {
		return errors.New("请先启动本人的无卡开发或带卡实例")
	}
	spec, err := storedInstanceSpec(db, inst)
	p.Queue = err == nil && spec.GpuCount == 0 && len(inst.GPUDeviceIDs) == 0 && launch == nil
	if err != nil || !p.Queue && (spec.GpuCount < 1 || spec.GpuCount > 2 || int64(len(inst.GPUDeviceIDs)) != spec.GpuCount || r.Cards != 0 && int64(r.Cards) != spec.GpuCount) {
		return errors.New("请核对已分配的显卡张数")
	}
	for i, id := range inst.GPUDeviceIDs {
		if !gpuUUID.MatchString(id) || slices.Contains(inst.GPUDeviceIDs[:i], id) {
			return errors.New("无法核实显卡身份")
		}
	}
	p.Cards = spec.GpuCount
	node, err := containerNode(ctx, &inst)
	if err != nil || !value(node.IsOnShelf) {
		return errors.New("节点不可用，请联系管理员")
	}
	cli, err := dockerService.CreateDockerClient(node)
	if err != nil {
		return errors.New("无法连接隔离引擎")
	}
	defer cli.Close()
	id := value(inst.ContainerId)
	info, err := cli.Inspect(ctx, id)
	if err != nil || !runningTrainingContainer(info, id) || info.HostConfig == nil {
		return errors.New("请刷新并确认实例正在运行")
	}
	if r.ID != 0 && (r.NodeID != node.ID || r.Container != id || r.Boot != info.State.StartedAt || r.Image != info.Image || r.DirectoryID != value(inst.WorkDirectoryID)) {
		return errors.New("实例批次或挂载已变化")
	}
	r.NodeID, r.Container, r.Boot, r.Image, r.DirectoryID = node.ID, id, info.State.StartedAt, info.Image, value(inst.WorkDirectoryID)
	p.Boot = fmt.Sprintf("%x", sha256.Sum256([]byte(id+"/"+r.Boot)))
	var plan model.ShutdownPlan
	if db.Where("instance_id = ? AND owner_id = ? AND run_key = ? AND status = ?", inst.ID, r.OwnerID, shutdownKey(inst, node.ID, r.Boot), "pending").Find(&plan).Error != nil {
		return errors.New("无法核实本次运行的关机计划，请刷新")
	}
	if plan.InstanceID != 0 {
		p.ShutdownAt, p.Interrupt = &plan.At, plan.Interrupt
	}
	if !probeImageID.MatchString(info.Image) || registry.CheckImage(imageregistry.ImageRegistry{Address: &info.Image}, node.ID) != nil {
		return errors.New("训练镜像未通过本节点验证，请选择已验证镜像")
	}
	p.Image, p.CPU, p.Memory = info.Image, spec.CpuCores, spec.MemoryGb
	h := info.HostConfig
	validDevices := len(h.DeviceRequests) == 0 && p.Queue
	if !p.Queue {
		validDevices = len(h.DeviceRequests) == 1 && h.DeviceRequests[0].Driver == "nvidia" && h.DeviceRequests[0].Count == 0 && slices.Equal(h.DeviceRequests[0].DeviceIDs, inst.GPUDeviceIDs)
	}
	if !validDevices || len(h.Devices) != 0 || len(h.DeviceCgroupRules) != 0 || h.Memory != spec.MemoryGb<<30 || h.NanoCPUs != spec.CpuCores*1e9 || verifyLayer(ctx, cli, id, spec.SystemDiskGb) != nil {
		return errors.New("设备分配或实例限额无法核实，请联系管理员")
	}
	if _, err = CheckNetworkIsolation(ctx, cli, id); err != nil {
		return errors.New("实例隔离未就绪，请联系管理员")
	}
	user, err := PersonalRuntimeUser(ctx, &inst, info)
	if err != nil || user == "" || strings.HasPrefix(user, "0:") {
		return errors.New("无法核实本人运行身份和 /data 挂载")
	}
	p.Mounts = []string{}
	err = filemanager.WithStoredDatasetDirectories(r.OwnerID, inst.MigratedLegacy, inst.MountedDatasets, inst.DatasetMounts, func(mounts []model.DatasetMount) error {
		if !slices.Equal(mounts, inst.DatasetMounts) || len(info.Mounts) != len(mounts)+1 {
			return errTraining
		}
		for _, m := range mounts {
			found := false
			for _, actual := range info.Mounts {
				if actual.Type == "bind" && actual.Source == m.Source && actual.Destination == m.Target && !actual.RW {
					found = true
					break
				}
			}
			if !found {
				return errTraining
			}
			p.Mounts = append(p.Mounts, m.Target)
		}
		return nil
	})
	if err != nil {
		return errors.New("数据集权限或只读挂载已变化，请重新确认")
	}
	// A preview must not count as activity or postpone idle reclamation.
	var directory model.WorkDirectory
	if db.First(&directory, r.DirectoryID).Error != nil || directory.IdleSince != nil || directory.NodeID != node.ID {
		return errors.New("工作目录已变化，请刷新")
	}
	scope, err := openAuthorizedWorkDirectory(directory, r.OwnerID, false)
	if err != nil {
		return errors.New("无法打开本人工作目录")
	}
	defer scope.Close()
	if r.Project != "/data" {
		dir, err := scope.Stat(strings.TrimPrefix(r.Project, "/data/"))
		if err != nil || !dir.IsDir() {
			return errors.New("项目目录不存在或无法安全访问，请检查 /data 下的真实目录")
		}
	}
	// Read the kernel limit without configuring or repairing it on a GET.
	limits, err := storageLimits(db)
	project := projectID("workspace", r.OwnerID)
	if err != nil || !quotaEnabled() || scope.BindProject(project, false) != nil {
		return ErrStorageQuota
	}
	p.Storage = limits.usage("workspace", r.OwnerID).LimitGiB
	actual, used, err := scope.ProjectQuota(project, 0)
	if err != nil || actual <= 0 || actual != p.Storage {
		return ErrStorageQuota
	}
	if used >= uint64(actual)<<30 {
		return errors.New("工作空间额度已用完，请先清理文件或申请扩容")
	}
	quota, err := quotaSnapshot(ctx, r.OwnerID, inst.ID)
	if err != nil || len(quota.Accounts) != 1 || quota.Accounts[0].Limit == nil {
		return errors.New("账号额度无法核实，请联系管理员")
	}
	a := quota.Accounts[0]
	p.GPULimit = a.Limit.GPU
	if r.Cards == 0 && (p.Queue || p.Cards == 2) {
		p.Dual = dualTrainingGap(db, a, inst.ID)
	}
	if p.Queue {
		if _, err := trainingCipher(); err != nil {
			return err
		}
		spec, err = switchPreset(spec.ResourceSpec, node, int64(max(1, r.Cards)))
		if err != nil {
			return err
		}
		p.CPU, p.Memory = spec.CpuCores, spec.MemoryGb
	}
	// Queued dual submissions are checked against their requested window in prepareQueue.
	if err = checkAccountQuota(ctx, a, inst.ID, spec); err != nil && !(p.Queue && r.Cards == 2 && r.ID == 0) {
		if errors.Is(err, ErrQuota) {
			return err
		}
		return errors.New("可用计算额度不足或无法确认，请检查个人额度和其他实例")
	}
	if !p.Queue && r.Cards == 2 && r.ID == 0 {
		if !currentTrainingGrant(ctx, db, r) {
			return errTraining
		}
		if err := trainingWindow(ctx, db, r, nil, time.Now().UTC()); err != nil {
			return err
		}
	}
	cfg := feishuConfig()
	var b model.NoticeBinding
	if rev, _ := channelEnabled(db, cfg); rev != "" && db.Where("owner_id = ? AND app_id = ?", r.OwnerID, cfg.App).First(&b).Error == nil {
		p.Feishu = b.AccountUUID == account.UUID && b.SessionVersion == account.SessionVersion && b.AuthorityID == account.AuthorityId && b.ComputeRole == account.ComputeRole && subscribed(b, "training")
	}
	if r.Notification == "feishu" && !p.Feishu {
		return errors.New("请先绑定飞书并订阅训练通知，或选择仅站内通知")
	}
	var count int64
	if db.Model(&model.TrainingRun{}).Where("instance_id = ? AND id <> ? AND finished_at IS NULL", inst.ID, r.ID).Count(&count).Error != nil || count != 0 || !trainingQuiet(ctx, cli, info) {
		return errors.New("实例有其他任务或状态不明，请关闭终端和编辑器后刷新")
	}
	if launch != nil {
		latest, err := cli.Inspect(ctx, id)
		if err != nil || !runningTrainingContainer(latest, id) || latest.State.StartedAt != r.Boot || !trainingDevicesMatch(r, &inst, latest) {
			return errors.New("实例已重启，请刷新")
		}
		if err := CaptureTrainingMetadata(ctx, db, r, inst, cli, user); err != nil {
			return errTraining
		}
		r.LaunchDevices = slices.Clone(inst.GPUDeviceIDs)
		return launch(cli, user)
	}
	return nil
}
