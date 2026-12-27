package system

import (
	"context"
	"errors"
	"fmt"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common"
	systemReq "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

//@author: [piexlmax](https://github.com/piexlmax)
//@function: Register
//@description: 用户注册
//@param: u model.SysUser
//@return: userInter system.SysUser, err error

type UserService struct{}

var UserServiceApp = new(UserService)

func (userService *UserService) Register(u system.SysUser) (userInter system.SysUser, err error) {
	var user system.SysUser
	if !errors.Is(global.GVA_DB.Where("username = ?", u.Username).First(&user).Error, gorm.ErrRecordNotFound) { // 判断用户名是否注册
		return userInter, errors.New("用户名已注册")
	}
	// 否则 附加uuid 密码hash加密 注册
	u.Password = utils.BcryptHash(u.Password)
	u.UUID = uuid.New()
	err = global.GVA_DB.Create(&u).Error
	return u, err
}

//@author: [piexlmax](https://github.com/piexlmax)
//@author: [SliverHorn](https://github.com/SliverHorn)
//@function: Login
//@description: 用户登录
//@param: u *model.SysUser
//@return: err error, userInter *model.SysUser

func (userService *UserService) Login(u *system.SysUser) (userInter *system.SysUser, err error) {
	if nil == global.GVA_DB {
		return nil, fmt.Errorf("db not init")
	}

	var user system.SysUser
	err = global.GVA_DB.Where("username = ?", u.Username).Preload("Authorities").Preload("Authority").First(&user).Error
	if err == nil {
		if !utils.BcryptCheck(u.Password, user.Password) {
			return nil, errors.New("密码错误")
		}
		if user.ExternalSub != nil {
			hash, sub := user.Password, *user.ExternalSub
			if err := utils.ReconcileComputeGrant(context.Background(), &user); err != nil {
				return nil, err
			}
			// A successful bcrypt check proves possession of a pre-flag password.
			// Race first-time setup against the exact hash and validated grant.
			account := global.GVA_DB.Session(&gorm.Session{Logger: logger.Discard}).Model(&system.SysUser{}).
				Where("id = ? AND uuid = ? AND external_sub = ? AND password = ? AND enable = 1 AND pulse_disabled = ?", user.ID, user.UUID, sub, hash, false)
			if !user.LocalPasswordSet {
				result := account.Session(&gorm.Session{}).Where("local_password_set = ?", false).Update("local_password_set", true)
				if result.Error != nil {
					return nil, result.Error
				}
			}
			if err := account.Where("local_password_set = ?", true).Preload("Authority").Preload("Authorities").First(&user).Error; err != nil {
				return nil, err
			}
		}
		if !user.ComputeAccessEnabled() {
			return nil, utils.ErrMedAIAccessChanged
		}
		MenuServiceApp.UserAuthorityDefaultRouter(&user)
	}
	return &user, err
}

//@author: [piexlmax](https://github.com/piexlmax)
//@function: ChangePassword
//@description: 修改用户密码
//@param: u *model.SysUser, newPassword string
//@return: err error

func (userService *UserService) ChangePassword(u *system.SysUser, newPassword string) (err error) {
	var user system.SysUser
	err = global.GVA_DB.Select("id, password").Where("id = ?", u.ID).First(&user).Error
	if err != nil {
		return err
	}
	if ok := utils.BcryptCheck(u.Password, user.Password); !ok {
		return errors.New("原密码错误")
	}
	pwd := utils.BcryptHash(newPassword)
	err = global.GVA_DB.Model(&user).Update("password", pwd).Error
	return err
}

//@author: [piexlmax](https://github.com/piexlmax)
//@function: GetUserInfoList
//@description: 分页获取数据
//@param: info request.PageInfo
//@return: err error, list interface{}, total int64

func (userService *UserService) GetUserInfoList(info systemReq.GetUserList) (list interface{}, total int64, err error) {
	limit := info.PageSize
	offset := info.PageSize * (info.Page - 1)
	db := global.GVA_DB.Model(&system.SysUser{})
	var userList []system.SysUser

	if info.NickName != "" {
		db = db.Where("nick_name LIKE ?", "%"+info.NickName+"%")
	}
	if info.Phone != "" {
		db = db.Where("phone LIKE ?", "%"+info.Phone+"%")
	}
	if info.Username != "" {
		db = db.Where("username LIKE ?", "%"+info.Username+"%")
	}
	if info.Email != "" {
		db = db.Where("email LIKE ?", "%"+info.Email+"%")
	}

	err = db.Count(&total).Error
	if err != nil {
		return
	}
	err = db.Limit(limit).Offset(offset).Preload("Authorities").Preload("Authority").Find(&userList).Error
	type listItem struct {
		system.SysUser
		PulseLinked      bool  `json:"pulseLinked"`
		LocalSelfService *bool `json:"localSelfService,omitempty"`
	}
	items := make([]listItem, len(userList))
	for i, user := range userList {
		items[i] = listItem{SysUser: user, PulseLinked: user.ExternalSub != nil}
		if localMemberAccount(user) {
			enabled := user.HasLocalMemberGrant()
			items[i].LocalSelfService = &enabled
		}
	}
	return items, total, err
}

//@author: [piexlmax](https://github.com/piexlmax)
//@function: SetUserAuthority
//@description: 设置一个用户的权限
//@param: uuid uuid.UUID, authorityId string
//@return: err error

func (userService *UserService) SetUserAuthority(id uint, authorityId uint) (err error) {

	assignErr := global.GVA_DB.Where("sys_user_id = ? AND sys_authority_authority_id = ?", id, authorityId).First(&system.SysUserAuthority{}).Error
	if errors.Is(assignErr, gorm.ErrRecordNotFound) {
		return UserEditError("该用户无此角色")
	}
	if assignErr != nil {
		return assignErr
	}

	var authority system.SysAuthority
	err = global.GVA_DB.Where("authority_id = ?", authorityId).First(&authority).Error
	if err != nil {
		return err
	}
	var authorityMenu []system.SysAuthorityMenu
	var authorityMenuIDs []string
	err = global.GVA_DB.Where("sys_authority_authority_id = ?", authorityId).Find(&authorityMenu).Error
	if err != nil {
		return err
	}

	for i := range authorityMenu {
		authorityMenuIDs = append(authorityMenuIDs, authorityMenu[i].MenuId)
	}

	var authorityMenus []system.SysBaseMenu
	err = global.GVA_DB.Preload("Parameters").Where("id in (?)", authorityMenuIDs).Find(&authorityMenus).Error
	if err != nil {
		return err
	}
	hasMenu := false
	for i := range authorityMenus {
		if authorityMenus[i].Name == authority.DefaultRouter {
			hasMenu = true
			break
		}
	}
	if !hasMenu {
		return UserEditError("找不到默认路由,无法切换本角色")
	}

	// A linked account cannot switch back to a previously assigned role.
	result := global.GVA_DB.Model(&system.SysUser{}).Where("id = ? AND external_sub IS NULL AND local_self_service = ?", id, false).Update("authority_id", authorityId)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return UserEditError("无法切换当前账号的角色")
	}
	return nil
}

// UserEditError contains only validation messages suitable for the client.
type UserEditError string

func (e UserEditError) Error() string { return string(e) }

func localMemberAccount(user system.SysUser) bool {
	return user.ExternalSub == nil && user.AuthorityId == system.MedAIMemberAuthority &&
		len(user.Authorities) == 1 && user.Authorities[0].AuthorityId == system.MedAIMemberAuthority
}

// Keep the account UUID stable: local runtime identities and work directories
// depend on it. Invalidate old sessions and SSH registrations atomically.
func (s *UserService) SetLocalSelfService(operator, id uint, enabled bool) error {
	if operator != system.MedAIAdminAuthority || id == 0 || AuthorityServiceApp.CheckAuthorityIDAuth(operator, system.MedAIMemberAuthority) != nil {
		return UserEditError("仅算力管理员可设置本地自助权限")
	}
	return global.GVA_DB.Transaction(func(tx *gorm.DB) error {
		var u system.SysUser
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Preload("Authorities").First(&u, id).Error; err != nil {
			return err
		}
		if !localMemberAccount(u) || u.UUID == uuid.Nil || (enabled && u.Enable != 1) {
			return UserEditError("请核对本地账号的启用状态和成员角色")
		}
		if u.HasLocalMemberGrant() == enabled && u.LocalSelfService == enabled {
			return nil
		}
		role := ""
		if enabled {
			role = "member"
		}
		result := tx.Model(&u).Where("external_sub IS NULL AND uuid = ? AND session_version = ? AND authority_id = ?", u.UUID, u.SessionVersion, u.AuthorityId).
			Updates(map[string]any{"compute_role": role, "local_self_service": enabled, "session_version": gorm.Expr("session_version + 1")})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return UserEditError("账号已变更，请刷新后重试")
		}
		return tx.Where("owner_id = ?", id).Delete(&instance.SSHKey{}).Error
	})
}

func (userService *UserService) SetUserAuthorities(operatorAuthorityID, userID uint, authorityIDs []uint) error {
	if len(authorityIDs) == 0 {
		return UserEditError("请选择角色")
	}
	return updateUser(operatorAuthorityID, userID, authorityIDs, nil)
}

// EditUser treats an omitted role array as a profile-only edit.
func (userService *UserService) EditUser(operatorAuthorityID uint, req systemReq.ChangeUserInfo) error {
	if req.AuthorityIds != nil && len(req.AuthorityIds) == 0 {
		return UserEditError("请选择角色")
	}
	return updateUser(operatorAuthorityID, req.ID, req.AuthorityIds, &req)
}

func updateUser(operatorAuthorityID, userID uint, authorityIDs []uint, profile *systemReq.ChangeUserInfo) error {
	for _, target := range authorityIDs {
		if err := AuthorityServiceApp.CheckAuthorityIDAuth(operatorAuthorityID, target); err != nil {
			return UserEditError("无权分配所选角色")
		}
	}
	return global.GVA_DB.Transaction(func(tx *gorm.DB) error {
		var user system.SysUser
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", userID).First(&user).Error; err != nil {
			return err
		}
		// Preserve the last verified revision before a local change rotates the UUID.
		if err := utils.MigrateSSHGrant(tx, &user); err != nil {
			return err
		}
		updates := make(map[string]any)
		if len(authorityIDs) > 0 {
			if err := assignUserRoles(tx, operatorAuthorityID, &user, authorityIDs, updates); err != nil {
				return err
			}
		}
		if profile != nil {
			updates["nick_name"] = profile.NickName
			updates["header_img"] = profile.HeaderImg
			updates["phone"] = profile.Phone
			updates["email"] = profile.Email
			if profile.Enable != 0 {
				updates["enable"] = profile.Enable
				if profile.Enable != 1 && user.Enable == 1 {
					revokeUserSessions(&user, updates)
				}
			}
		}
		// Linked keys follow Pulse session rotations. Local revocation must
		// also end the registration so restoring the role cannot revive it.
		_, rotated := updates["uuid"]
		_, localRevoked := updates["session_version"]
		if rotated || (localRevoked && user.LocalSelfService) {
			if err := tx.Where("owner_id = ?", user.ID).Delete(&instance.SSHKey{}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&user).Updates(updates).Error
	})
}

func revokeUserSessions(user *system.SysUser, updates map[string]any) {
	// Independent accounts use UUID for runtime ownership. Linked accounts
	// use their stable subject and reserve the revision for Pulse.
	if user.ExternalSub == nil {
		updates["session_version"] = gorm.Expr("session_version + 1")
	} else {
		updates["uuid"] = uuid.New()
	}
}

func assignUserRoles(tx *gorm.DB, operatorAuthorityID uint, user *system.SysUser, authorityIDs []uint, updates map[string]any) error {
	updates["authority_id"] = authorityIDs[0]
	if user.ExternalSub != nil {
		if operatorAuthorityID != system.MedAIAdminAuthority {
			return UserEditError("仅算力管理员可修改绑定账号角色")
		}
		if len(authorityIDs) != 1 {
			return UserEditError("绑定账号只能配置一个算力角色")
		}
		role := system.MedAIComputeRole(authorityIDs[0])
		if role == "" {
			return UserEditError("不支持的算力角色")
		}
		if role == "member" && user.SessionVersion == 0 {
			return UserEditError("缺少有效的周报会话版本，无法分配自助成员角色")
		}
		if user.ComputeRole != role || user.AuthorityId != authorityIDs[0] {
			updates["compute_role"] = role
			revokeUserSessions(user, updates)
		}
	} else {
		if user.LocalSelfService && (len(authorityIDs) != 1 || authorityIDs[0] != system.MedAIMemberAuthority) {
			updates["compute_role"] = ""
			updates["local_self_service"] = false
			revokeUserSessions(user, updates)
		} else if user.AuthorityId != authorityIDs[0] {
			revokeUserSessions(user, updates)
		}
	}
	if err := tx.Where("sys_user_id = ?", user.ID).Delete(&system.SysUserAuthority{}).Error; err != nil {
		return err
	}
	links := make([]system.SysUserAuthority, len(authorityIDs))
	for i, target := range authorityIDs {
		links[i] = system.SysUserAuthority{SysUserId: user.ID, SysAuthorityAuthorityId: target}
	}
	return tx.Create(&links).Error
}

//@author: [piexlmax](https://github.com/piexlmax)
//@function: DeleteUser
//@description: 删除用户
//@param: id float64
//@return: err error

func (userService *UserService) DeleteUser(id int) (err error) {
	return global.GVA_DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("id = ?", id).Delete(&system.SysUser{}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&[]system.SysUserAuthority{}, "sys_user_id = ?", id).Error; err != nil {
			return err
		}
		return nil
	})
}

//@author: [piexlmax](https://github.com/piexlmax)
//@function: SetUserInfo
//@description: 设置用户信息
//@param: reqUser model.SysUser
//@return: err error, user model.SysUser

func (userService *UserService) SetUserInfo(req system.SysUser) error {
	return userService.EditUser(0, systemReq.ChangeUserInfo{
		ID: req.ID, NickName: req.NickName, HeaderImg: req.HeaderImg,
		Phone: req.Phone, Email: req.Email, Enable: req.Enable,
	})
}

//@author: [piexlmax](https://github.com/piexlmax)
//@function: SetSelfInfo
//@description: 设置用户信息
//@param: reqUser model.SysUser
//@return: err error, user model.SysUser

func (userService *UserService) SetSelfInfo(req system.SysUser) error {
	return global.GVA_DB.Model(&system.SysUser{}).
		Where("id=?", req.ID).
		Updates(req).Error
}

//@author: [piexlmax](https://github.com/piexlmax)
//@function: SetSelfSetting
//@description: 设置用户配置
//@param: req datatypes.JSON, uid uint
//@return: err error

func (userService *UserService) SetSelfSetting(req common.JSONMap, uid uint) error {
	return global.GVA_DB.Model(&system.SysUser{}).Where("id = ?", uid).Update("origin_setting", req).Error
}

//@author: [piexlmax](https://github.com/piexlmax)
//@author: [SliverHorn](https://github.com/SliverHorn)
//@function: GetUserInfo
//@description: 获取用户信息
//@param: uuid uuid.UUID
//@return: err error, user system.SysUser

func (userService *UserService) GetUserInfo(uuid uuid.UUID) (user system.SysUser, err error) {
	var reqUser system.SysUser
	err = global.GVA_DB.Preload("Authorities").Preload("Authority").First(&reqUser, "uuid = ?", uuid).Error
	if err != nil {
		return reqUser, err
	}
	MenuServiceApp.UserAuthorityDefaultRouter(&reqUser)
	return reqUser, err
}

//@author: [SliverHorn](https://github.com/SliverHorn)
//@function: FindUserById
//@description: 通过id获取用户信息
//@param: id int
//@return: err error, user *model.SysUser

func (userService *UserService) FindUserById(id int) (user *system.SysUser, err error) {
	var u system.SysUser
	err = global.GVA_DB.Where("id = ?", id).First(&u).Error
	return &u, err
}

//@author: [SliverHorn](https://github.com/SliverHorn)
//@function: FindUserByUuid
//@description: 通过uuid获取用户信息
//@param: uuid string
//@return: err error, user *model.SysUser

func (userService *UserService) FindUserByUuid(uuid string) (user *system.SysUser, err error) {
	var u system.SysUser
	if err = global.GVA_DB.Where("uuid = ?", uuid).First(&u).Error; err != nil {
		return &u, errors.New("用户不存在")
	}
	return &u, nil
}

//@author: [piexlmax](https://github.com/piexlmax)
//@function: ResetPassword
//@description: 修改用户密码
//@param: ID uint
//@return: err error

func (userService *UserService) ResetPassword(ID uint, password string) error {
	hash := utils.BcryptHash(password)
	if hash == "" {
		return errors.New("密码无效")
	}
	result := global.GVA_DB.Session(&gorm.Session{Logger: logger.Discard}).Model(&system.SysUser{}).
		Where("id = ? AND external_sub IS NULL", ID).Update("password", hash)
	if result.Error != nil || result.RowsAffected != 1 {
		return errors.New("仅支持重置本地账号密码")
	}
	return nil
}
