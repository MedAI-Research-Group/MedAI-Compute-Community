package initialize

import (
	"strconv"

	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func ensureMedAISystemMenus(tx *gorm.DB) error {
	names := [][4]string{
		{"hostSystem", "系统", "Setting", "view/layout/index.vue"},
		{"hostFiles", "文件", "FolderOpened", "view/hostSystem/files.vue"},
		{"hostMonitor", "监控", "DataLine", "view/hostSystem/monitor.vue"},
		{"hostProcesses", "进程管理", "List", "view/hostSystem/processes.vue"},
		{"hostSsh", "SSH 管理", "Connection", "view/hostSystem/ssh.vue"},
		{"hostDisk", "磁盘管理", "Coin", "view/hostSystem/disk.vue"},
		{"hostAudit", "操作审计", "List", "view/hostSystem/audit.vue"},
		{"portForward", "端口转发", "Connection", "plugin/portforward/view/portForward.vue"},
		{"datasets", "数据集", "FolderOpened", "view/datasets/index.vue"},
		{"models", "模型库", "Box", "view/models/index.vue"},
		{"transfers", "传输中心", "Switch", "view/transfers/index.vue"},
	}
	admin := strconv.Itoa(adminRole)
	links := make([]system.SysAuthorityMenu, 0, len(names))
	ids := make([]uint, 0, len(names))
	var parent uint
	for i, item := range names {
		menu := system.SysBaseMenu{Name: item[0]}
		parentID, order := parent, 9+i
		switch item[0] {
		case "datasets":
			parentID, order = 0, 8
		case "models":
			parentID, order = 0, 9
		case "transfers":
			parentID, order = 0, 10
		case "hostSystem":
			order = 11
		}
		if err := tx.Where("name = ?", item[0]).Assign(map[string]any{
			"path": item[0], "title": item[1], "icon": item[2], "component": item[3],
			"parent_id": parentID, "sort": order, "hidden": false,
		}).FirstOrCreate(&menu).Error; err != nil {
			return err
		}
		if i == 0 {
			parent = menu.ID
		}
		if system.IsMedAIAdminMenu(menu.Name) {
			ids = append(ids, menu.ID)
		}
		links = append(links, system.SysAuthorityMenu{MenuId: strconv.FormatUint(uint64(menu.ID), 10), AuthorityId: admin})
	}
	if err := tx.Where("sys_base_menu_id IN ? AND sys_authority_authority_id <> ?", ids, admin).Delete(&system.SysAuthorityMenu{}).Error; err != nil {
		return err
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&links).Error
}
