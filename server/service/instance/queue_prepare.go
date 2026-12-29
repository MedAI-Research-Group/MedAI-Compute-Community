package instance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	registry "github.com/flipped-aurora/gin-vue-admin/server/service/imageregistry"
	"gorm.io/gorm"
)

func queueOwner(db *gorm.DB, r *model.GPURequest) (model.Instance, error) {
	var u system.SysUser
	var inst model.Instance
	if db.First(&u, r.OwnerID).Error != nil || !u.CanUsePersonalTools() ||
		db.Where("id = ? AND user_id = ?", r.InstanceID, r.OwnerID).First(&inst).Error != nil ||
		inst.ProvisionedSpec == nil || value(inst.ContainerId) == "" || value(inst.NodeId) <= 0 {
		return inst, errQueueChanged
	}
	if r.OwnerUUID != "" && (u.UUID.String() != r.OwnerUUID || r.SessionVersion != u.SessionVersion || r.NodeID != uint(*inst.NodeId)) {
		return inst, errQueueChanged
	}
	r.OwnerUUID = u.UUID.String()
	r.SessionVersion = u.SessionVersion
	r.NodeID = uint(*inst.NodeId)
	return inst, nil
}

func queueImage(ctx context.Context, inst model.Instance, node *computenode.ComputeNode) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cli, err := dockerService.CreateDockerClient(node)
	if err != nil {
		return errors.New("无法连接容器引擎核验训练镜像")
	}
	defer cli.Close()
	c, err := cli.Inspect(ctx, value(inst.ContainerId))
	if err != nil || c.ID != value(inst.ContainerId) || !probeImageID.MatchString(c.Image) {
		return errors.New("无法核验当前环境的训练镜像")
	}
	return registry.CheckImage(imageregistry.ImageRegistry{Address: &c.Image}, node.ID)
}

func prepareQueue(ctx context.Context, db *gorm.DB, r *model.GPURequest, in QueueInput, p model.GPUQueuePolicy, now time.Time) error {
	if in.InstanceID == 0 || in.GPUs < 1 || in.GPUs > 2 || in.GPUs > p.MaxCards || in.ShortJob && (in.StartsAt != nil || in.EndsAt == nil || !in.EndsAt.After(now.Add(6*time.Minute))) || !in.ShortJob && (in.StartsAt == nil) != (in.EndsAt == nil) {
		return errors.New("请核对实例、卡数和时段")
	}
	rows, err := activeRequests(db)
	if err != nil {
		return errQueueChanged
	}
	var others []model.GPURequest
	for _, q := range rows {
		if q.ID == r.ID {
			continue
		}
		if q.OwnerID == r.OwnerID {
			return errors.New("已有排队、预约或保留，请先取消原请求")
		}
		others = append(others, q)
	}
	changed := r.AllowBorrow != in.AllowBorrow || !slices.Equal(r.GPUChoices, in.GPUChoices) ||
		r.InstanceID != in.InstanceID || r.GPUs != in.GPUs || !sameTime(r.StartsAt, in.StartsAt) || !sameTime(r.EndsAt, in.EndsAt)
	if changed {
		r.IdleCandidate, r.IdleAllocation, r.IdleDecision = "", 0, ""
		r.CreatedAt = now
		r.Priority = false
		r.NodeID = 0
		r.OwnerUUID = ""
	}
	r.InstanceID = in.InstanceID
	r.GPUs = in.GPUs
	r.GPUChoices = slices.Clone(in.GPUChoices)
	r.AllowBorrow = in.AllowBorrow
	r.ShortJob = in.ShortJob
	r.StartsAt = in.StartsAt
	r.EndsAt = in.EndsAt
	r.AutoStart = in.AutoStart
	r.AllowSwitch = in.AutoStart && in.AllowSwitch
	inst, err := queueOwner(db, r)
	if err != nil {
		return err
	}
	if err := checkSwitchSettled(ctx, inst.ID); err != nil {
		return err
	}
	var node computenode.ComputeNode
	if db.First(&node, r.NodeID).Error != nil || value(node.DockerAddress) != localDockerAddress || !value(node.IsOnShelf) || value(node.GpuCount) < r.GPUs || value(node.GpuName) == "" {
		return errors.New("节点未开放所需 GPU")
	}
	if inst.WorkDirectoryID == nil || inst.ProvisionedSpec.SystemDiskGb <= 0 {
		return errMemberMounts
	}
	if err := queueImage(ctx, inst, &node); err != nil {
		return err
	}
	expireSwitchPreviews()
	if _, held := switchPreviews[inst.ID]; held {
		return errSwitchChanged
	}
	r.OriginalCID = value(inst.ContainerId)
	r.OriginalRun = ""
	if value(inst.ContainerStatus) == "running" {
		if inst.ProvisionedSpec.GpuCount > 0 {
			return errors.New("请先归还已分配显卡")
		}
		if r.AllowSwitch {
			run, err := switchActivity(ctx, &inst, &node)
			if err != nil {
				return errors.New("存在任务或无法核实当前运行，请改用手动领取")
			}
			r.OriginalRun = run
		}
	} else if !computeReleased(value(inst.ContainerStatus)) {
		return errQueueChanged
	}
	target, _ := switchPreset(*inst.ProvisionedSpec, &node, r.GPUs)
	target.SystemDiskGb = 0
	inspect := WithGPUChoices(queueContext(ctx, r.ID, true), r.GPUChoices)
	free, err := remainingResources(inspect, []computenode.ComputeNode{node}, inst.ID)
	if err != nil {
		return errQueueChanged
	}
	capacity := free[int64(node.ID)]
	capacity.forMember(r.OwnerID, r.AllowBorrow && r.StartsAt == nil)
	if capacity.gpuUnavailable || int64(len(capacity.cards)) < r.GPUs {
		return errors.New("GPU 健康或容器引擎尚未通过核验")
	}
	if r.GPUChoices != nil {
		ids, err := capacity.resolveChoices(r.GPUChoices, r.GPUs)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if capacity.card(id).RequestsPaused {
				return errors.New("管理员已暂停该显卡的申请，请重新选卡")
			}
		}
	}
	if in.training && r.GPUs == 2 {
		if r.StartsAt != nil && (!r.StartsAt.After(now) || r.EndsAt == nil || !r.EndsAt.After(*r.StartsAt)) {
			return errors.New("预约需要未来的有效时段")
		}
		run := model.TrainingRun{OwnerID: r.OwnerID, InstanceID: r.InstanceID, Cards: 2, Minutes: in.minutes}
		if err := trainingWindow(ctx, db, &run, &model.GPURequest{StartsAt: r.StartsAt, EndsAt: r.EndsAt, ShortJob: r.ShortJob}, now); err != nil {
			if !errors.Is(err, errTrainingCoverage) {
				return err
			}
			r.Status = "authorization"
			r.Reason = "待授权，请申请覆盖所需时段的双卡额度；批准后重新排队或核验预约"
			r.TrainingWaitlist = in.Waitlist
			return nil
		}
	}
	if r.StartsAt == nil {
		if err := checkComputeQuota(ctx, r.OwnerID, inst.ID, target); err != nil {
			return err
		}
		if in.IdleCandidate != "" {
			r.IdleCandidate = in.IdleCandidate
			candidate, ok := resolveIdleCandidate(ctx, db, *r, capacity)
			if !ok || len(r.GPUChoices) > 0 && !slices.Contains(r.GPUChoices, capacity.card(candidate.allocation.Device).choice()) {
				return errors.New("闲置卡状态或申请资格已变化，请刷新总览")
			}
			r.IdleAllocation = candidate.allocation.ID
		}
		if changed && !in.training && in.IdleCandidate == "" && capacity.canDispatch(target, *r) && bookingPeak(others, node.ID, now, r.EndsAt) == 0 {
			ahead := false
			for _, q := range others {
				if capacity.compete(q, *r) && q.Status == "queued" && (q.StartsAt == nil || !q.StartsAt.After(now)) {
					ahead = true
					break
				}
			}
			if !ahead {
				return errors.New("当前有可用设备，请直接选择带卡开机")
			}
		}
		r.Status = "queued"
		r.Reason = "等待可用设备"
		return nil
	}
	start, end := r.StartsAt.UTC(), r.EndsAt.UTC()
	if !start.After(now) || !end.After(start) {
		return errors.New("预约需要未来的有效时段")
	}
	r.StartsAt = &start
	r.EndsAt = &end
	if err := windowQuota(ctx, db, *r); err != nil {
		return err
	}
	group := capacity.bookings(others, node.ID)[capacity.pool(r.OwnerID)]
	unit := queueTarget(1)
	fits := func(from, to time.Time) bool {
		if len(r.GPUChoices) > 0 {
			if _, err := capacity.selectedDevices(target, r.GPUChoices, r.OwnerID); err != nil {
				return false
			}
			for _, q := range group {
				if overlapsBooking(q, from, &to) && choicesOverlap(q.GPUChoices, r.GPUChoices) {
					return false
				}
			}
		}
		return bookingPeak(group, node.ID, from, &to)+r.GPUs <= capacity.gpuSlots(target) &&
			bookingPeak(others, node.ID, from, &to)+r.GPUs <= min(capacity.cpu/unit.CPU, capacity.memory/unit.MemoryGiB)
	}
	if !fits(start, end) {
		hint := "当前容量无法保证，可选择时段候补"
		var alternative time.Time
		for _, q := range others {
			if q.NodeID != r.NodeID || q.Status != "booked" || q.EndsAt == nil || !q.EndsAt.After(start) || !alternative.IsZero() && !q.EndsAt.Before(alternative) {
				continue
			}
			until := q.EndsAt.Add(end.Sub(start))
			if fits(*q.EndsAt, until) {
				alternative = *q.EndsAt
			}
		}
		if !alternative.IsZero() {
			hint = fmt.Sprintf("时段冲突，可尝试 %s 至 %s，提交时重新核验额度和容量", planTime(alternative), planTime(alternative.Add(end.Sub(start))))
		}
		if !in.Waitlist {
			return errors.New(hint)
		}
		r.Status = "queued"
		r.Reason = "时段候补，开始前不占用显卡。" + hint
		return nil
	}
	r.Status = "booked"
	r.Reason = "预约已确认"
	return nil
}
func sameTime(a, b *time.Time) bool {
	return a == nil && b == nil || a != nil && b != nil && a.Equal(*b)
}
func checkConcurrentCards(db *gorm.DB, a quotaAccount, requested int64) error {
	p, err := queuePolicy(db)
	if err != nil {
		return errQueueChanged
	}
	if requested > p.MaxCards {
		return fmt.Errorf("%w，单次申请上限 %d 张 GPU", ErrQuota, p.MaxCards)
	}
	p.MaxCards = max(p.MaxCards, a.contributed)
	if a.Unverified || a.Used.GPU+a.Reserved.GPU+requested > p.MaxCards {
		return fmt.Errorf("%w，账号并发上限 %d 张 GPU（含已保留）", ErrQuota, p.MaxCards)
	}
	return nil
}

func windowQuota(ctx context.Context, db *gorm.DB, r model.GPURequest) error {
	report, err := quotaSnapshot(ctx, r.OwnerID, r.InstanceID)
	if err != nil || len(report.Accounts) != 1 {
		return errQueueChanged
	}
	a := report.Accounts[0]
	if err := checkConcurrentCards(db, a, r.GPUs); err != nil {
		return err
	}
	base := a.Limit
	if a.BaseLimit != nil {
		base = a.BaseLimit
	}
	if base == nil {
		var u system.SysUser
		if db.First(&u, r.OwnerID).Error == nil && u.AuthorityId == system.MedAIAdminAuthority {
			return nil
		}
		return ErrQuota
	}
	need := queueTarget(r.GPUs)
	fits := func(l amounts) bool {
		return !a.Unverified && l.GPU >= r.GPUs+a.Used.GPU+a.Reserved.GPU && l.Running > a.Used.Running+a.Reserved.Running && l.CPU >= need.CPU+a.Used.CPU+a.Reserved.CPU && l.MemoryGiB >= need.MemoryGiB+a.Used.MemoryGiB+a.Reserved.MemoryGiB
	}
	if fits(*base) {
		return nil
	}
	var grant model.GPUGrant
	if db.Where("owner_id = ? AND instance_id = ? AND status = ? AND starts_at <= ? AND ends_at >= ? AND reviewer_id > 0 AND reviewer_id <> owner_id", r.OwnerID, r.InstanceID, "approved", *r.StartsAt, *r.EndsAt).Order("id DESC").First(&grant).Error == nil && fits(WithGrant(*base, grant.GPU, grant.CPU, grant.MemoryGiB)) {
		return nil
	}
	return errTrainingCoverage
}
