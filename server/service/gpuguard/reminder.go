package gpuguard

import (
	"errors"
	"fmt"
	"sync"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
)

const ReminderText = "管理员准备重启算力服务器，请保存工作并关闭所有算力平台标签页。如仍需使用，请及时联系管理员。"
const reminderLife = 5 * time.Minute

var reminders = struct {
	sync.Mutex
	sent map[uint]time.Time
}{sent: make(map[uint]time.Time)}

func Reminder(id uint) string {
	reminders.Lock()
	defer reminders.Unlock()
	if at, ok := reminders.sent[id]; ok && (at.IsZero() || time.Since(at) < reminderLife) {
		if at.IsZero() {
			return ""
		}
		return fmt.Sprint(at.Unix())
	}
	delete(reminders.sent, id)
	return ""
}

// Only currently blocking accounts may receive the fixed, local-only message.
func Remind(db *gorm.DB, actor, target uint) error {
	if actor == 0 || target == 0 || actor == target {
		return errors.New("请选择其他正在访问的账号")
	}
	available := false
	for _, v := range Visitors(actor) {
		if v.UserID == target {
			available = true
			break
		}
	}
	if !available {
		return errors.New("该账号已不在等待名单中，无需提醒")
	}
	reminders.Lock()
	now := time.Now()
	if last, ok := reminders.sent[target]; ok && (last.IsZero() || now.Sub(last) < reminderLife) {
		reminders.Unlock()
		return errors.New("5 分钟内已提醒过该成员")
	}
	reminders.sent[target] = time.Time{}
	reminders.Unlock()
	n := model.Notice{OwnerID: target, Kind: "maintenance", Event: fmt.Sprintf("maintenance-%d", now.UnixNano()), Message: ReminderText, Status: "local"}
	err := db.Create(&n).Error
	reminders.Lock()
	defer reminders.Unlock()
	if err != nil {
		delete(reminders.sent, target)
		return errors.New("站内提醒发送失败")
	}
	reminders.sent[target] = now
	return nil
}
