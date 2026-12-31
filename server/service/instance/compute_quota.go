package instance

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"gorm.io/gorm/clause"
)

type amounts = model.ComputeAmounts

type quotaAccount struct {
	contributed   int64
	OwnerID       uint     `json:"ownerId"`
	Username      string   `json:"username"`
	NickName      string   `json:"nickName"`
	GrantEligible bool     `json:"grantEligible"`
	Unverified    bool     `json:"unverified"`
	Override      bool     `json:"override"`
	BaseLimit     *amounts `json:"baseLimit,omitempty"`
	Limit         *amounts `json:"limit"`
	Used          amounts  `json:"used"`
	Reserved      amounts  `json:"reserved"`
	Available     *amounts `json:"available"`
}
type quotaReport struct {
	Default  *amounts       `json:"default,omitempty"`
	HasGPU   bool           `json:"hasGPU"`
	Accounts []quotaAccount `json:"accounts"`
}

func SetComputeQuota(ctx context.Context, owner uint, limit *amounts) error {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	if owner != 0 {
		if db.Select("id").First(&system.SysUser{}, owner).Error != nil {
			return fmt.Errorf("无法确认账号")
		}
		if limit == nil {
			return db.Where("owner_id = ?", owner).Delete(&model.ComputeQuota{}).Error
		}
	}
	if limit == nil || min(limit.Instances, limit.Running, limit.CPU, limit.MemoryGiB, limit.GPU) < 0 || max(limit.Instances, limit.Running, limit.CPU, limit.MemoryGiB, limit.GPU) > math.MaxInt32 {
		return fmt.Errorf("计算配额必须为 0 至 2147483647 的整数")
	}
	return db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&model.ComputeQuota{OwnerID: owner, ComputeAmounts: *limit}).Error
}

func ComputeQuotaReport(ctx context.Context, owner uint) (quotaReport, error) {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	return quotaSnapshot(ctx, owner, 0)
}

func quotaSnapshot(ctx context.Context, owner, exclude uint) (quotaReport, error) {
	var report quotaReport
	db := global.GVA_DB.WithContext(ctx)
	var devices int64
	if err := db.Model(&computenode.ComputeNode{}).Where("is_on_shelf = ? AND docker_address = ? AND gpu_count > 0", true, localDockerAddress).Count(&devices).Error; err != nil {
		return report, err
	}
	report.HasGPU = devices > 0
	var rows []model.ComputeQuota
	var users []system.SysUser
	limits := db.Model(&model.ComputeQuota{})
	accounts := db.Select("id", "username", "nick_name", "authority_id", "compute_role", "enable", "session_version", "external_sub", "pulse_disabled", "local_self_service").Order("id")
	if owner != 0 {
		limits = limits.Where("owner_id IN ?", []uint{0, owner})
		accounts = accounts.Where("id = ?", owner)
	}
	if err := limits.Find(&rows).Error; err != nil {
		return report, err
	}
	if err := accounts.Find(&users).Error; err != nil {
		return report, err
	}
	byID := map[uint]*amounts{}
	for i := range rows {
		byID[rows[i].OwnerID] = &rows[i].ComputeAmounts
	}
	if owner == 0 {
		report.Default = byID[0]
	}
	// Contributed GPUs increase only the owner's GPU ceiling. Preserve
	// explicit suspensions (zero), and all non-GPU limits.
	contributed := map[uint]int64{}
	if report.HasGPU {
		local := db.Model(&computenode.ComputeNode{}).Select("id").Where("is_on_shelf = ? AND docker_address = ? AND gpu_count > 0", true, localDockerAddress)
		var shares []model.GPUOwnership
		query := db.Select("owner_id").Where("node_id IN (?) AND owner_id > 0", local)
		if owner != 0 {
			query = query.Where("owner_id = ?", owner)
		}
		if err := query.Find(&shares).Error; err != nil {
			return report, err
		}
		for _, share := range shares {
			contributed[share.OwnerID]++
		}
	}
	tracked := map[uint]*quotaAccount{}
	report.Accounts = make([]quotaAccount, 0, len(users))
	for _, user := range users {
		limit, override := byID[user.ID]
		if !override {
			limit = byID[0]
		}
		if limit != nil && limit.GPU > 0 && contributed[user.ID] > limit.GPU {
			personal := *limit
			personal.GPU = contributed[user.ID]
			limit = &personal
		}
		a := quotaAccount{
			OwnerID: user.ID, Username: user.Username, NickName: user.NickName,
			GrantEligible: user.AuthorityId == system.MedAIMemberAuthority && user.ComputeRole == "member" && user.ComputeAccessEnabled(),
			contributed:   contributed[user.ID], Limit: limit, Override: override,
		}
		report.Accounts = append(report.Accounts, a)
		tracked[user.ID] = &report.Accounts[len(report.Accounts)-1]
	}
	var instances []model.Instance
	q := db.Where("user_id > 0")
	if owner != 0 {
		q = q.Where("user_id = ?", owner)
	}
	if err := q.Find(&instances).Error; err != nil {
		return report, err
	}
	nodes := map[int64]*computenode.ComputeNode{}
	for _, inst := range instances {
		a := tracked[uint(value(inst.UserId))]
		if a == nil {
			continue
		}
		status := value(inst.ContainerStatus)
		if inst.ID == exclude {
			a.Used.Instances++
			continue
		}
		var node *computenode.ComputeNode
		if status != "creating" && value(inst.ContainerId) != "" {
			id := value(inst.NodeId)
			node = nodes[id]
			if node == nil && id > 0 {
				node = new(computenode.ComputeNode)
				if db.Unscoped().First(node, id).Error != nil {
					node = nil
				}
				nodes[id] = node
			}
			if node == nil {
				status = "unknown"
			} else {
				var err error
				status, _, err = reconcileState(ctx, &inst, node)
				if err != nil && status != "unknown" {
					return report, err
				}
			}
		}
		if status == "creating" {
			a.Reserved.Instances++
		} else {
			a.Used.Instances++
		}
		if computeReleased(status) {
			continue
		}
		spec, err := recordLegacySpec(ctx, db, &inst, node)
		if err != nil {
			a.Unverified = true
			continue
		}
		used := &a.Reserved
		if status == "running" {
			used = &a.Used
		}
		used.Running++
		used.CPU += spec.CpuCores
		used.MemoryGiB += spec.MemoryGb
		used.GPU += spec.GpuCount
	}
	reserveSwitchQuota(tracked, exclude)
	if err := reserveQueueQuota(ctx, tracked, exclude); err != nil {
		return report, err
	}
	for _, a := range tracked {
		if a.Limit == nil || a.Unverified {
			continue
		}
		if owner != 0 {
			gpu, cpu, mem := GrantLimit(db, owner, exclude, time.Now())
			effective := WithGrant(*a.Limit, gpu, cpu, mem)
			if effective != *a.Limit {
				a.BaseLimit = a.Limit
				a.Limit = &effective
			}
		}
		l, u, r := a.Limit, a.Used, a.Reserved
		a.Available = &amounts{
			Instances: max(0, l.Instances-u.Instances-r.Instances),
			Running:   max(0, l.Running-u.Running-r.Running),
			CPU:       max(0, l.CPU-u.CPU-r.CPU),
			MemoryGiB: max(0, l.MemoryGiB-u.MemoryGiB-r.MemoryGiB),
			GPU:       max(0, l.GPU-u.GPU-r.GPU),
		}
	}
	return report, nil
}

var ErrQuota = errors.New("个人计算配额不足")
var ErrNodeCapacity = errors.New("节点资源不足")

// Called under provisionMu. A restart replaces its own reservation.
func checkComputeQuota(ctx context.Context, owner, exclude uint, spec instanceSpec) error {
	// Legacy unowned containers remain under node admission.
	if owner == 0 {
		return nil
	}
	report, err := quotaSnapshot(ctx, owner, exclude)
	if err != nil {
		return err
	}
	if len(report.Accounts) != 1 {
		return fmt.Errorf("无法核实实例所有者")
	}
	return checkAccountQuota(ctx, report.Accounts[0], exclude, spec)
}

func checkAccountQuota(ctx context.Context, a quotaAccount, exclude uint, spec instanceSpec) error {
	if spec.GpuCount > 0 {
		if err := checkConcurrentCards(global.GVA_DB.WithContext(ctx), a, spec.GpuCount); err != nil {
			return err
		}
	}
	if a.Limit == nil {
		var user system.SysUser
		if global.GVA_DB.WithContext(ctx).Select("authority_id").First(&user, a.OwnerID).Error == nil && user.AuthorityId == system.MedAIAdminAuthority {
			return nil
		}
		return fmt.Errorf("%w，请联系管理员配置额度", ErrQuota)
	}
	if a.Available == nil {
		return fmt.Errorf("%w，暂时无法核实已有实例规格，请联系管理员核对", ErrQuota)
	}
	f := a.Available
	var total int64
	if exclude == 0 {
		total = 1
	}
	for _, d := range []struct {
		name, unit string
		need, free int64
	}{
		{"实例总数", "个", total, f.Instances}, {"同时运行", "个", 1, f.Running}, {"CPU", "核", spec.CpuCores, f.CPU}, {"内存", "GiB", spec.MemoryGb, f.MemoryGiB}, {"GPU", "张", spec.GpuCount, f.GPU},
	} {
		if d.need > d.free {
			advice := "请停止其他实例、减少申请或联系管理员"
			if d.name == "实例总数" {
				advice = "请删除不再使用的实例或联系管理员"
			}
			return fmt.Errorf("%w：%s 申请 %d %s，可用 %d %s，缺口 %d %s。%s", ErrQuota, d.name, d.need, d.unit, d.free, d.unit, d.need-d.free, d.unit, advice)
		}
	}
	return nil
}
