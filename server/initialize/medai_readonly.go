package initialize

import (
	"fmt"
	"net/http"
	"strconv"

	gormadapter "github.com/casbin/gorm-adapter/v3"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func EnsureMedAIReadOnlyRoles() error {
	enforcer := utils.GetCasbin()
	if enforcer == nil {
		return fmt.Errorf("cannot initialize Casbin")
	}
	if err := global.GVA_DB.Transaction(reconcileMedAIReadOnlyRoles); err != nil {
		return err
	}
	if err := enforcer.LoadPolicy(); err != nil {
		return err
	}
	return enforcer.InvalidateCache()
}

func reconcileMedAIReadOnlyRoles(tx *gorm.DB) error {
	if err := ensureMedAISystemMenus(tx); err != nil {
		return err
	}
	workDirectories := system.SysBaseMenu{Name: "workDirectories"}
	if err := tx.Where("name = ?", workDirectories.Name).Assign(map[string]any{
		"path": workDirectories.Name, "title": "工作目录", "icon": "FolderOpened",
		"component": "view/workDirectories/index.vue", "parent_id": 0, "sort": 3, "hidden": false,
	}).FirstOrCreate(&workDirectories).Error; err != nil {
		return err
	}
	link := system.SysAuthorityMenu{MenuId: strconv.FormatUint(uint64(workDirectories.ID), 10), AuthorityId: strconv.Itoa(adminRole)}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&link).Error; err != nil {
		return err
	}
	roles := []system.SysAuthority{
		{AuthorityId: system.MedAILegacyAuthority, AuthorityName: "只读成员", ParentId: ptr(uint(0)), DefaultRouter: "dashboard"},
		{AuthorityId: system.MedAIMemberAuthority, AuthorityName: "自助成员", ParentId: ptr(uint(0)), DefaultRouter: "dashboard"},
	}
	apis := system.MedAIReadOnlyAPIs()
	rules := make([]gormadapter.CasbinRule, 0, len(roles)*len(apis))
	for i := range roles {
		authority := &roles[i]
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "authority_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"authority_name", "default_router", "parent_id", "deleted_at"}),
		}).Create(authority).Error; err != nil {
			return err
		}
		names := []string{"dashboard", "instance", "workDirectories", "datasets", "models"}
		if authority.AuthorityId == system.MedAIMemberAuthority {
			names = append(names, "transfers")
		}
		var menus []system.SysBaseMenu
		if err := tx.Where("parent_id = 0 AND name IN ?", names).Find(&menus).Error; err != nil {
			return err
		}
		if len(menus) != len(names) {
			return fmt.Errorf("missing compute menus for authority %d", authority.AuthorityId)
		}
		if err := tx.Model(authority).Association("SysBaseMenus").Replace(&menus); err != nil {
			return err
		}
		role := strconv.FormatUint(uint64(authority.AuthorityId), 10)
		if err := tx.Where("ptype = ? AND v0 = ?", "p", role).Delete(&gormadapter.CasbinRule{}).Error; err != nil {
			return err
		}
		allowed := apis[:]
		if authority.AuthorityId == system.MedAIMemberAuthority {
			allowed = append(allowed, system.MemberContainerAPIs()...)
		}
		for _, api := range allowed {
			rules = append(rules, gormadapter.CasbinRule{Ptype: "p", V0: role, V1: api[1], V2: api[0]})
		}
	}
	if err := tx.Create(&rules).Error; err != nil {
		return err
	}
	if err := ensureMedAIAPI(tx, system.SysApi{Path: "/instance/environmentInventory", Method: "GET", ApiGroup: apiGroups["instance"], Description: "查看环境清单"}, false); err != nil {
		return err
	}
	if err := ensureMedAIAPI(tx, system.SysApi{Path: "/instance/dependencies", Method: "POST", ApiGroup: apiGroups["instance"], Description: "导出环境依赖"}, false); err != nil {
		return err
	}
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		if err := ensureMedAIAPI(tx, system.SysApi{Path: "/instance/snapshots", Method: method, ApiGroup: apiGroups["instance"], Description: "个人环境快照"}, false); err != nil {
			return err
		}
		if err := ensureMedAIAPI(tx, system.SysApi{Path: "/instance/sshKeys", Method: method, ApiGroup: apiGroups["instance"], Description: "个人 SSH 公钥"}, false); err != nil {
			return err
		}
	}
	for _, method := range []string{"GET", "POST", "PUT"} {
		if err := ensureMedAIAPI(tx, system.SysApi{Path: "/instance/transfers", Method: method, ApiGroup: apiGroups["instance"], Description: "传输中心"}, false); err != nil {
			return err
		}
		if err := ensureMedAIAPI(tx, system.SysApi{Path: "/instance/idle", Method: method, ApiGroup: apiGroups["instance"], Description: "实例闲置提醒"}, method == "PUT"); err != nil {
			return err
		}
	}
	if err := ensureMedAIAPI(tx, system.SysApi{Path: "/instance/idleStop", Method: http.MethodPost, ApiGroup: apiGroups["instance"], Description: "复核并停止闲置实例"}, true); err != nil {
		return err
	}
	if err := ensureMedAIAPI(tx, system.SysApi{Path: "/user/localPassword", Method: http.MethodGet, ApiGroup: "系统用户", Description: "查看算力登录名"}, false); err != nil {
		return err
	}
	if err := ensureMedAIAPI(tx, system.SysApi{Path: "/user/localPassword", Method: http.MethodPost, ApiGroup: "系统用户", Description: "首次设置算力登录密码"}, false); err != nil {
		return err
	}
	for _, item := range []struct {
		name, desc         string
		read, write, admin bool
	}{
		{"gpuQueue", "GPU 排队和预约", true, true, false},
		{"gpuOptions", "查看可选显卡", true, false, false},
		{"gpuSharing", "查看 GPU 归属", true, false, false},
		{"gpuSharing", "配置 GPU 归属", false, true, true},
		{"gpuRecall", "收回本人贡献的显卡", false, true, false},
		{"gpuGrant", "多卡申请和审批", true, true, false},
		{"shutdownPlan", "定时关机", true, true, false},
		{"remoteSSH", "VS Code 连接配置", true, false, false},
		{"training", "训练跟踪", true, true, false},
		{"jupyter", "个人 JupyterLab", false, true, false},
		{"tensorboard", "个人 TensorBoard", false, true, false},
		{"notices", "站内消息与订阅", true, true, false},
		{"gpuUsage", "用量报表", true, false, false},
		{"gpuUsage", "报表查看权限", false, true, true},
		{"switchSpec", "切换开机规格", false, true, false},
		{"switchProgress", "查看开机规格切换进度", true, false, false},
		{"gpuInventory", "核验 GPU 设备", true, true, true},
		{"specCapacity", "查看规格节点容量", true, false, true},
	} {
		for method, enabled := range map[string]bool{"GET": item.read, "POST": item.write} {
			if !enabled {
				continue
			}
			if err := ensureMedAIAPI(tx, system.SysApi{Path: "/instance/" + item.name, Method: method, ApiGroup: apiGroups["instance"], Description: item.desc}, item.admin); err != nil {
				return err
			}
		}
	}
	if err := ensureMedAIAPI(tx, resetInstancePasswordAPI(), false); err != nil {
		return err
	}
	if err := ensureMedAIAPI(tx, system.SysApi{Path: "/instance/revealPassword", Method: http.MethodPost, ApiGroup: apiGroups["instance"], Description: "查看本人容器 SSH 密码"}, false); err != nil {
		return err
	}
	if err := tx.Where("ptype = ? AND v1 = ? AND v0 NOT IN ?", "p", "/instance/createInstance", []string{strconv.Itoa(adminRole), strconv.Itoa(system.MedAIMemberAuthority)}).Delete(&gormadapter.CasbinRule{}).Error; err != nil {
		return err
	}
	if err := ensureMedAIAPI(tx, system.SysApi{Path: "/instance/createInstance", Method: http.MethodPost, ApiGroup: apiGroups["instance"], Description: "新建容器"}, false); err != nil {
		return err
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		if err := ensureMedAIAPI(tx, system.SysApi{Path: "/instance/storageQuota", Method: method, ApiGroup: apiGroups["instance"], Description: "持久存储硬配额"}, method == http.MethodPut); err != nil {
			return err
		}
		if err := ensureMedAIAPI(tx, system.SysApi{Path: "/instance/computeQuota", Method: method, ApiGroup: apiGroups["instance"], Description: "账号计算配额"}, method == http.MethodPut); err != nil {
			return err
		}
		if err := ensureMedAIAPI(tx, system.SysApi{Path: "/instance/systemDisk", Method: method, ApiGroup: apiGroups["instance"], Description: "实例系统盘硬配额"}, true); err != nil {
			return err
		}
	}
	for _, group := range []string{"instance", "hostSystem", "datasets", "workDirectories"} {
		for _, action := range [][3]string{
			{http.MethodGet, "list", "浏览目录"},
			{http.MethodGet, "content", "预览文件"},
			{http.MethodGet, "raw", "读取原始文件"},
			{http.MethodPut, "content", "保存文件"},
			{http.MethodPost, "create", "新建文件"},
			{http.MethodPost, "mkdir", "新建目录"},
			{http.MethodPost, "rename", "移动文件"},
			{http.MethodPost, "upload", "上传文件"},
			{http.MethodDelete, "delete", "删除文件"},
		} {
			api := system.SysApi{Path: "/" + group + "/files/" + action[1], Method: action[0], ApiGroup: apiGroups[group], Description: action[2]}
			workspace := group == "instance" || group == "workDirectories"
			if err := ensureMedAIAPI(tx, api, !workspace); err != nil {
				return err
			}
		}
	}
	for _, action := range [][3]string{
		{http.MethodGet, "/list", "查看工作目录"},
		{http.MethodGet, "/copies", "查看工作目录复制记录"},
		{http.MethodPut, "/owner", "设置工作目录归属"},
		{http.MethodPost, "/copy", "复制工作目录"},
		{http.MethodDelete, "/delete", "永久删除工作目录"},
	} {
		api := system.SysApi{Path: "/workDirectories" + action[1], Method: action[0], ApiGroup: apiGroups["workDirectories"], Description: action[2]}
		if err := ensureMedAIAPI(tx, api, action[1] != "/list"); err != nil {
			return err
		}
	}
	if err := tx.Where("ptype = ? AND v0 <> ? AND (v1 LIKE ? OR v1 LIKE ?)", "p", strconv.Itoa(adminRole), "/hostSystem/%", "/datasets/%").Delete(&gormadapter.CasbinRule{}).Error; err != nil {
		return err
	}
	if err := ensureMedAIAPI(tx, system.SysApi{Path: "/datasets/tree", Method: http.MethodGet, ApiGroup: apiGroups["datasets"], Description: "数据集目录树"}, true); err != nil {
		return err
	}
	for _, action := range [][3]string{
		{http.MethodGet, "/audit", "算力操作审计"},
		{http.MethodPost, "/gpuMaintenance", "GPU 自检与维护安排"},
		{http.MethodGet, "/devComponents", "开发环境组件"},
		{http.MethodPost, "/devComponents", "缓存开发环境组件"},
		{http.MethodDelete, "/devComponents", "删除开发环境组件缓存"},
		{http.MethodGet, "/networkPolicy", "查看网络策略与审计"},
		{http.MethodPost, "/networkPolicy", "添加科研服务例外"},
		{http.MethodDelete, "/networkPolicy", "撤回科研服务例外"},
		{http.MethodGet, "/memberContainers", "成员容器与资源用量"},
		{http.MethodGet, "/monitor", "历史主机监控"},
		{http.MethodGet, "/processes", "主机进程列表"},
		{http.MethodGet, "/processes/:pid", "主机进程详情"},
		{http.MethodPost, "/processes/:pid/kill", "终止主机进程"},
		{http.MethodGet, "/ssh/overview", "SSH 状态"},
		{http.MethodGet, "/ssh/account", "服务器账号监控"},
		{http.MethodGet, "/disk/overview", "磁盘与工作区用量"},
		{http.MethodPost, "/disk/prune", "清理 Docker 悬空镜像与构建缓存"},
	} {
		api := system.SysApi{Path: "/hostSystem" + action[1], Method: action[0], ApiGroup: apiGroups["hostSystem"], Description: action[2]}
		if err := ensureMedAIAPI(tx, api, true); err != nil {
			return err
		}
	}
	return nil
}

func ensureMedAIAPI(tx *gorm.DB, api system.SysApi, adminOnly bool) error {
	if err := tx.Where("path = ? AND method = ?", api.Path, api.Method).FirstOrCreate(&api).Error; err != nil {
		return err
	}
	admin := strconv.Itoa(adminRole)
	policy := tx.Where("ptype = ? AND v1 = ? AND v2 = ?", "p", api.Path, api.Method)
	if adminOnly {
		if err := policy.Session(&gorm.Session{}).Where("v0 <> ?", admin).Delete(&gormadapter.CasbinRule{}).Error; err != nil {
			return err
		}
	}
	rule := gormadapter.CasbinRule{Ptype: "p", V0: admin, V1: api.Path, V2: api.Method}
	return policy.Where("v0 = ?", admin).FirstOrCreate(&rule).Error
}
