package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/plugin/portforward/model"
	"github.com/flipped-aurora/gin-vue-admin/server/plugin/portforward/model/request"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

var (
	PortForward       = new(portForward)
	forwarderMgr      *ForwarderManager
	forwarderOnceInit sync.Once
	mutation          sync.Mutex
)

type portForward struct{}

// initForwarderManager 初始化转发器管理器
func initForwarderManager() {
	forwarderOnceInit.Do(func() { forwarderMgr = GetForwarderManager(global.GVA_LOG) })
}

func ruleTarget(rule *model.PortForward) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ip, err := InstanceTargetIP(ctx, rule)
	if err != nil {
		return fmt.Errorf("请选择已运行的目标容器")
	}
	rule.TargetIP = ip
	var count int64
	if err := global.GVA_DB.Model(&model.PortForward{}).
		Where("source_ip = ? AND source_port = ? AND id <> ?", rule.SourceIP, rule.SourcePort, rule.ID).
		Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("公网端口已分配")
	}
	return nil
}

func (s *portForward) CreatePortForward(rule *model.PortForward) error {
	mutation.Lock()
	defer mutation.Unlock()
	if err := ruleTarget(rule); err != nil {
		return err
	}
	initForwarderManager()
	err := global.GVA_DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(rule).Error; err != nil {
			return err
		}
		if rule.Status {
			return forwarderMgr.StartPortForward(rule)
		}
		return nil
	})
	if err != nil && rule.ID != 0 {
		_ = forwarderMgr.StopPortForward(rule.ID)
	}
	return err
}

func (s *portForward) DeletePortForward(id string) error {
	return s.DeletePortForwardByIds([]string{id})
}

func (s *portForward) DeletePortForwardByIds(ids []string) error {
	return deletePortForwards(global.GVA_DB.Where("id IN ?", ids))
}

func (s *portForward) DeleteInstanceForwards(id uint) error {
	return deletePortForwards(global.GVA_DB.Where("instance_id = ?", id))
}

func deletePortForwards(query *gorm.DB) error {
	mutation.Lock()
	defer mutation.Unlock()
	var rules []model.PortForward
	if err := query.Session(&gorm.Session{}).Find(&rules).Error; err != nil {
		return err
	}
	if err := query.Delete(&model.PortForward{}).Error; err != nil {
		return err
	}
	initForwarderManager()
	for _, rule := range rules {
		_ = forwarderMgr.StopPortForward(rule.ID)
	}
	return nil
}

func (s *portForward) UpdatePortForward(rule model.PortForward) error {
	mutation.Lock()
	defer mutation.Unlock()
	old, err := s.GetPortForward(strconv.FormatUint(uint64(rule.ID), 10))
	if err != nil {
		return err
	}
	return updateRule(old, rule)
}

func updateRule(old, rule model.PortForward) error {
	if err := ruleTarget(&rule); err != nil {
		return err
	}
	initForwarderManager()
	wasRunning := forwarderMgr.IsRunning(rule.ID)
	_ = forwarderMgr.StopPortForward(rule.ID)
	err := global.GVA_DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.PortForward{}).Where("id = ?", rule.ID).
			Select("SourceIP", "SourcePort", "Protocol", "TargetIP", "TargetPort", "InstanceID", "OwnerID", "Status", "Description").
			Updates(&rule).Error; err != nil {
			return err
		}
		if rule.Status {
			return forwarderMgr.StartPortForward(&rule)
		}
		return nil
	})
	if err != nil {
		_ = forwarderMgr.StopPortForward(rule.ID)
		if wasRunning {
			err = errors.Join(err, forwarderMgr.StartPortForward(&old))
		}
	}
	return err
}

// GetPortForward 根据ID获取端口转发规则
// Author [BMad Orchestrator]
func (s *portForward) GetPortForward(ID string) (portForward model.PortForward, err error) {
	err = global.GVA_DB.Where("id = ?", ID).First(&portForward).Error
	return
}

// GetPortForwardList 分页获取端口转发规则列表
// Author [BMad Orchestrator]
func (s *portForward) GetPortForwardList(info request.PortForwardSearch, owner uint) (list []model.PortForward, total int64, err error) {
	limit := info.PageSize
	offset := info.PageSize * (info.Page - 1)
	// 创建db
	db := global.GVA_DB.Model(&model.PortForward{})
	if owner != 0 {
		db = db.Where("owner_id = ?", owner)
	}
	var portForwards []model.PortForward

	// 如果有条件搜索 下方会自动创建搜索语句
	if info.SourceIP != "" {
		db = db.Where("source_ip LIKE ?", "%"+info.SourceIP+"%")
	}
	if info.SourcePort != 0 {
		db = db.Where("source_port = ?", info.SourcePort)
	}
	if info.Protocol != "" {
		db = db.Where("protocol = ?", info.Protocol)
	}
	if info.TargetIP != "" {
		db = db.Where("target_ip LIKE ?", "%"+info.TargetIP+"%")
	}
	if info.Status != nil {
		db = db.Where("status = ?", *info.Status)
	}

	err = db.Count(&total).Error
	if err != nil {
		return
	}

	if limit != 0 {
		db = db.Limit(limit).Offset(offset)
	}
	err = db.Order("created_at desc").Find(&portForwards).Error
	return portForwards, total, err
}

// UpdatePortForwardStatus 更新端口转发规则状态
// Author [BMad Orchestrator]
func (s *portForward) UpdatePortForwardStatus(id string, status bool) error {
	mutation.Lock()
	defer mutation.Unlock()
	rule, err := s.GetPortForward(id)
	if err != nil {
		return err
	}
	if !status {
		if err := global.GVA_DB.Model(&rule).Update("status", false).Error; err != nil {
			return err
		}
		initForwarderManager()
		_ = forwarderMgr.StopPortForward(rule.ID)
		return nil
	}
	updated := rule
	updated.Status = true
	return updateRule(rule, updated)
}

func (s *portForward) SyncAllPortForwards() error {
	initForwarderManager()
	var rules []model.PortForward
	if err := global.GVA_DB.Where("status = ?", true).Find(&rules).Error; err != nil {
		return err
	}
	for _, rule := range rules {
		if rule.SourceIP != os.Getenv("EVAL_FORWARD_BIND") || rule.SourcePort < 19000 ||
			rule.SourcePort > 19049 || rule.Protocol != "tcp" || rule.InstanceID == 0 {
			global.GVA_LOG.Warn("忽略超出转发端口范围的规则", zap.Uint("id", rule.ID))
			continue
		}
		if err := forwarderMgr.StartPortForward(&rule); err != nil {
			global.GVA_LOG.Error("无法恢复端口转发规则", zap.Uint("id", rule.ID), zap.Error(err))
		}
	}
	return nil
}

// GetForwarderStatus 获取端口转发运行状态
func (s *portForward) GetForwarderStatus(ID string) map[string]interface{} {
	initForwarderManager()
	id, _ := strconv.ParseUint(ID, 10, 32)
	return forwarderMgr.GetForwarderStatus(uint(id))
}

// GetAllForwarderStatus 获取所有端口转发运行状态
func (s *portForward) GetAllForwarderStatus(owner uint) map[string]interface{} {
	initForwarderManager()
	db := global.GVA_DB.Model(&model.PortForward{})
	if owner != 0 {
		db = db.Where("owner_id = ?", owner)
	}
	var rules []model.PortForward
	db.Find(&rules)
	runningIDs := make([]uint, 0)
	enabled := 0
	for _, rule := range rules {
		if rule.Status {
			enabled++
		}
		if forwarderMgr.IsRunning(rule.ID) {
			runningIDs = append(runningIDs, rule.ID)
		}
	}
	return map[string]interface{}{
		"total_rules":        len(rules),
		"running_forwarders": len(runningIDs),
		"running_ids":        runningIDs,
		"enabled_count":      enabled,
	}
}
