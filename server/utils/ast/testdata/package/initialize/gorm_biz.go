package initialize

import "github.com/flipped-aurora/gin-vue-admin/server/global"

func bizModel() error {
	db := global.GVA_DB
	return db.AutoMigrate()
}
