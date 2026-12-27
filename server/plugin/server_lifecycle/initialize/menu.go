package initialize

import (
	"context"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/plugin/plugin-tool/utils"
)

func Menu(ctx context.Context) {
	entities := []model.SysBaseMenu{
		{
			Path:      "server_lifecycle",
			Name:      "server_lifecycle",
			Hidden:    false,
			Component: "view/routerHolder.vue",
			Sort:      10,
			Meta: model.Meta{
				Title: "服务器生命周期",
				Icon:  "monitor",
			},
		},
		{
			Path:      "serverAsset",
			Name:      "serverAsset",
			Hidden:    false,
			Component: "plugin/server_lifecycle/view/server_lifecycle.vue",
			Sort:      1,
			Meta: model.Meta{
				Title: "服务器资产",
				Icon:  "menu",
			},
		},
	}
	utils.RegisterMenus(entities...)
}
