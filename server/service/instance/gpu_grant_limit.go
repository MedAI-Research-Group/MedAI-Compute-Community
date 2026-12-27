package instance

import (
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"gorm.io/gorm"
	"time"
)

// GrantLimit returns one absolute ceiling. A new-instance grant never
// authorizes a restart of another instance, and ceilings do not stack.
func GrantLimit(db *gorm.DB, owner, instanceID uint, at time.Time) (gpu, cpu, memory int64) {
	if owner == 0 {
		return
	}
	var grant model.GPUGrant

	err := db.Where("owner_id = ? AND instance_id = ? AND status = ? AND starts_at <= ? AND ends_at > ?", owner, instanceID, "approved", at.UTC(), at.UTC()).
		Where("reviewer_id > 0 AND reviewer_id <> owner_id").Order("id DESC").Limit(1).Find(&grant).Error
	if err != nil || grant.ID == 0 || !grantAccountEligible(db, owner, 0) {
		return
	}
	return grant.GPU, grant.CPU, grant.MemoryGiB
}

// WithGrant preserves explicit prohibitions and larger individual quotas.
func WithGrant(base model.ComputeAmounts, gpu, cpu, memory int64) model.ComputeAmounts {
	if min(base.GPU, base.CPU, base.MemoryGiB) > 0 {
		base.GPU = max(base.GPU, gpu)
		base.CPU = max(base.CPU, cpu)
		base.MemoryGiB = max(base.MemoryGiB, memory)
	}
	return base
}

func grantAccountEligible(db *gorm.DB, id, role uint) bool {
	var u system.SysUser
	if id == 0 || db.First(&u, id).Error != nil || !u.ComputeAccessEnabled() || role != 0 && role != u.AuthorityId {
		return false
	}
	return u.AuthorityId == system.MedAIAdminAuthority || u.AuthorityId == system.MedAIMemberAuthority && u.ComputeRole == "member"
}
