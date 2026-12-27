package initialize

import "gorm.io/gorm"

func Gorm(db *gorm.DB) error {
	return db.AutoMigrate()
}
