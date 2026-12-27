package instance

import (
	"errors"
	"os"
	"os/user"
	"slices"
	"strconv"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	runtimeIDBase    = 1000000
	maxRuntimeOwner  = 999999
	datasetReaderGID = 999999
)

var errRuntimeIdentity = errors.New("账号运行身份缺失或冲突，请联系管理员核对账号和宿主机 UID/GID 保留范围")

func resourceReaderGroups(resources []model.DatasetMount) []string {
	if len(resources) == 0 {
		return nil
	}
	return []string{strconv.Itoa(datasetReaderGID)}
}

func isRuntimeID(id int) bool { return id > runtimeIDBase && id <= runtimeIDBase+maxRuntimeOwner }

// The reserved interval is part of the storage format. Never wrap, probe
// for another free ID, or fall back to the web service identity.
func runtimeIdentity(db *gorm.DB, ownerID uint) (model.RuntimeIdentity, error) {
	var account system.SysUser
	if ownerID == 0 || ownerID > maxRuntimeOwner ||
		db.Select("uuid", "external_sub").Where("enable = 1").First(&account, ownerID).Error != nil || account.UUID == uuid.Nil {
		return model.RuntimeIdentity{}, errRuntimeIdentity
	}
	id := runtimeIDBase + int(ownerID)
	groups, err := os.Getgroups()
	if err != nil || id == os.Getuid() || id == os.Geteuid() || id == os.Getgid() || id == os.Getegid() || slices.Contains(groups, id) {
		return model.RuntimeIdentity{}, errRuntimeIdentity
	}
	_, userErr := user.LookupId(strconv.Itoa(id))
	_, groupErr := user.LookupGroupId(strconv.Itoa(id))
	var unknownUser user.UnknownUserIdError
	var unknownGroup user.UnknownGroupIdError
	if !errors.As(userErr, &unknownUser) || !errors.As(groupErr, &unknownGroup) {
		return model.RuntimeIdentity{}, errRuntimeIdentity
	}
	// Pulse rotates the local session UUID on revocation and role changes.
	// Use its immutable subject for linked accounts, retaining the independent
	// local UUID check for accounts without an upstream identity.
	key := account.UUID
	if account.ExternalSub != nil {
		if *account.ExternalSub == "" {
			return model.RuntimeIdentity{}, errRuntimeIdentity
		}
		key = uuid.NewSHA1(uuid.NameSpaceOID, []byte(*account.ExternalSub))
	}
	return model.RuntimeIdentity{OwnerID: ownerID, AccountUUID: key.String(), UnixID: id}, nil
}

func reserveIdentity(db *gorm.DB, identity model.RuntimeIdentity) error {
	if db.Clauses(clause.OnConflict{DoNothing: true}).Create(&identity).Error != nil {
		return errRuntimeIdentity
	}
	var stored model.RuntimeIdentity
	if db.First(&stored, identity.OwnerID).Error != nil || stored != identity {
		return errRuntimeIdentity
	}
	return nil
}
