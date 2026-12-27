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
	"github.com/moby/moby/client"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrDiskQuota       = errors.New("个人系统盘额度不足")
	ErrDiskUnavailable = errors.New("系统盘硬限制未核实")
)

func diskUnavailable(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w：%w", ErrDiskUnavailable, err)
}

type diskUsage struct {
	ReservedGiB int64  `json:"reservedGiB"`
	UsedBytes   *int64 `json:"usedBytes"`
	Unverified  int    `json:"unverified"`
}
type diskNode struct {
	ID          uint   `json:"id"`
	Name        string `json:"name"`
	CapacityGiB int64  `json:"capacityGiB"`
	Local       bool   `json:"local"`
	diskUsage
}
type diskAccount struct {
	diskUsage
	OwnerID  uint   `json:"ownerId"`
	Username string `json:"username"`
	LimitGiB int64  `json:"limitGiB"`
	Override bool   `json:"override"`
}
type diskEvent struct {
	Actor   uint      `json:"actor"`
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}
type diskReport struct {
	Events     []diskEvent   `json:"events"`
	Supported  bool          `json:"supported"`
	Reason     string        `json:"reason"`
	Configured bool          `json:"configured"`
	Nodes      []diskNode    `json:"nodes"`
	DefaultGiB int64         `json:"defaultGiB"`
	Accounts   []diskAccount `json:"accounts"`
}

func SetSystemDiskLimit(ctx context.Context, owner uint, limit *int64) error {
	provisionMu.Lock()
	defer provisionMu.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	if owner != 0 {
		var user system.SysUser
		if err := db.Select("id").First(&user, owner).Error; err != nil {
			return fmt.Errorf("无法确认账号")
		}
	}
	if limit == nil && owner != 0 {
		return db.Where("owner_id = ?", owner).Delete(&model.SystemDiskLimit{}).Error
	}
	if limit == nil || *limit < 0 || *limit > math.MaxInt64>>30 {
		return fmt.Errorf("系统盘额度必须为有效的非负整数 GiB")
	}
	return db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "owner_id"}}, DoUpdates: clause.AssignmentColumns([]string{"limit_gib"})}).Create(&model.SystemDiskLimit{OwnerID: owner, LimitGiB: *limit}).Error
}

func diskLimits(db *gorm.DB) (map[uint]int64, error) {
	var rows []model.SystemDiskLimit
	if err := db.Find(&rows).Error; err != nil {
		return nil, err
	}
	limits := map[uint]int64{}
	for _, row := range rows {
		limits[row.OwnerID] = row.LimitGiB
	}
	return limits, nil
}

func SystemDiskReport(ctx context.Context) (diskReport, error) {
	var report diskReport
	db := global.GVA_DB.WithContext(ctx)
	limits, err := diskLimits(db)
	if err != nil {
		return report, err
	}
	if err := db.Model(&system.SysOperationRecord{}).Select("user_id AS actor, created_at AS at, error_message AS message").Where("error_message LIKE ?", "system-disk: %").Order("id DESC").Limit(30).Scan(&report.Events).Error; err != nil {
		return report, err
	}
	report.DefaultGiB, report.Configured = limits[0]
	if err := SystemDiskReady(ctx); err != nil {
		report.Reason = err.Error()
	} else {
		report.Supported = true
	}
	owners := map[uint]*diskUsage{}
	nodes := map[uint]*diskUsage{}
	var hosts []computenode.ComputeNode
	if err := db.Find(&hosts).Error; err != nil {
		return report, err
	}
	for _, node := range hosts {
		local := value(node.DockerAddress) == localDockerAddress
		report.Nodes = append(report.Nodes, diskNode{ID: node.ID, Name: value(node.Name), CapacityGiB: value(node.SystemDisk), Local: local, diskUsage: diskUsage{UsedBytes: new(int64)}})
	}
	for i := range report.Nodes {
		n := &report.Nodes[i]
		if n.Local {
			nodes[n.ID] = &n.diskUsage
		} else {
			n.UsedBytes = nil
		}
	}
	var users []system.SysUser
	if err := db.Select("id", "username").Order("id").Find(&users).Error; err != nil {
		return report, err
	}
	for _, u := range users {
		limit, ok := limits[u.ID]
		if !ok {
			limit = report.DefaultGiB
		}
		report.Accounts = append(report.Accounts, diskAccount{diskUsage: diskUsage{UsedBytes: new(int64)}, OwnerID: u.ID, Username: u.Username, LimitGiB: limit, Override: ok})
	}
	for i := range report.Accounts {
		a := &report.Accounts[i]
		owners[a.OwnerID] = &a.diskUsage
	}
	var instances []model.Instance
	if err := db.Find(&instances).Error; err != nil {
		return report, err
	}
	cli, err := localDiskClient()
	if err == nil {
		defer cli.Close()
	}
	inspect, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, inst := range instances {
		node := nodes[uint(value(inst.NodeId))]
		spec, specErr := storedInstanceSpec(db, inst)
		var used *int64
		verified := false
		if node != nil && cli != nil && value(inst.ContainerId) != "" && inspect.Err() == nil {
			result, e := cli.ContainerInspect(inspect, *inst.ContainerId, client.ContainerInspectOptions{Size: true})
			details := result.Container
			if e == nil {
				if details.SizeRw != nil && *details.SizeRw >= 0 {
					used = details.SizeRw
				}
				verified = report.Supported && specErr == nil && spec.SystemDiskGb > 0 && details.HostConfig != nil && details.HostConfig.StorageOpt["size"] == fmt.Sprintf("%dG", spec.SystemDiskGb)
			}
		}
		for _, usage := range []*diskUsage{node, owners[uint(value(inst.UserId))]} {
			if usage == nil {
				continue
			}
			if specErr == nil {
				usage.ReservedGiB += spec.SystemDiskGb
			}
			if !verified {
				usage.Unverified++
			}
			if used == nil {
				usage.UsedBytes = nil
			} else if usage.UsedBytes != nil {
				*usage.UsedBytes += *used
			}
		}
	}
	return report, nil
}

// Called while provisionMu is held. Stopping a container keeps its writable layer.
func checkDiskAllowance(db *gorm.DB, owner uint, requested int64) error {
	limits, err := diskLimits(db)
	if err != nil {
		return err
	}
	limit, configured := limits[owner]
	if !configured {
		limit, configured = limits[0]
	}
	if requested < 0 || requested > math.MaxInt64>>30 {
		return diskUnavailable(errors.New("系统盘申请量无效"))
	}
	if !configured {
		var user system.SysUser
		if owner == 0 || db.Select("authority_id").First(&user, owner).Error != nil || user.AuthorityId != system.MedAIAdminAuthority {
			return diskUnavailable(errors.New("请联系管理员配置系统盘额度后再创建"))
		}
		return nil
	}
	if requested == 0 {
		return diskUnavailable(errors.New("已启用系统盘配额，请选择系统盘大于 0 GiB 的规格"))
	}
	remaining, err := remainingSystemDisk(db, owner, limit)
	if err != nil {
		return err
	}
	if requested > remaining {
		return fmt.Errorf("%w，申请 %d GiB，剩余 %d GiB，请减少申请或删除不再使用的实例", ErrDiskQuota, requested, remaining)
	}
	return nil
}

// RequireSystemDiskWrite checks an existing container before an interactive
// session or activation. A reduced aggregate limit must not prevent cleanup.
func RequireSystemDiskWrite(ctx context.Context, inst model.Instance) error {
	db := global.GVA_DB.WithContext(ctx)
	var owner system.SysUser
	if value(inst.UserId) <= 0 || db.Select("authority_id").First(&owner, *inst.UserId).Error != nil {
		return diskUnavailable(errors.New("系统盘归属无法核实，请管理员检查账号"))
	}
	if inst.ProvisionedSpec == nil || inst.ProvisionedSpec.SystemDiskGb <= 0 {
		if owner.AuthorityId == system.MedAIAdminAuthority {
			return RequireInstanceStorage(ctx, inst)
		}
		return fmt.Errorf("%w，请联系管理员迁移实例", ErrDiskUnavailable)
	}
	var node computenode.ComputeNode
	if value(inst.NodeId) <= 0 || db.First(&node, *inst.NodeId).Error != nil || value(node.DockerAddress) != localDockerAddress {
		return diskUnavailable(errors.New("系统盘节点无法核实，请联系管理员"))
	}
	if err := SystemDiskReady(ctx); err != nil {
		return err
	}
	cli, err := dockerService.CreateDockerClient(&node)
	if err != nil {
		return diskUnavailable(errors.New("系统盘连接失败，请检查 Docker 节点"))
	}
	defer cli.Close()
	inspect, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := verifyLayer(inspect, cli, value(inst.ContainerId), inst.ProvisionedSpec.SystemDiskGb); err != nil {
		return err
	}
	return RequireInstanceStorage(ctx, inst)
}

func remainingSystemDisk(db *gorm.DB, owner uint, limit int64) (int64, error) {
	return remainingSystemDiskExcept(db, owner, limit, 0)
}
func remainingSystemDiskExcept(db *gorm.DB, owner uint, limit int64, exclude uint) (int64, error) {
	var existing []model.Instance
	if err := db.Where("user_id = ? AND id <> ?", owner, exclude).Find(&existing).Error; err != nil {
		return 0, err
	}
	remaining := limit
	for _, inst := range existing {
		spec, err := storedInstanceSpec(db, inst)
		if err != nil || spec.SystemDiskGb <= 0 || inst.ProvisionedSpec == nil && value(inst.ContainerId) != "" {
			return 0, diskUnavailable(errors.New("已有实例系统盘额度无法核实，请联系管理员核对存量实例"))
		}
		remaining = max(0, remaining-spec.SystemDiskGb)
	}

	return remaining, nil
}
