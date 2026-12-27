package instance

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"fmt"
	"os"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var errSSHPasswordKey = errors.New("容器密码加密密钥不可用，请联系管理员")

// The key is provisioned separately from the database. Installations without
// a configured key retain the original hash-only behavior.
func sshPasswordCipher() (cipher.AEAD, error) {
	path := os.Getenv("MEDAI_SSH_PASSWORD_KEY_FILE")
	if path == "" {
		return nil, nil
	}
	key, err := os.ReadFile(path)
	if err != nil || len(key) != 32 {
		return nil, errSSHPasswordKey
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errSSHPasswordKey
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// Bind each encrypted copy to its owner, instance and specific password hash.
func passwordContext(owner, id uint, hash string) []byte {
	return fmt.Appendf(nil, "instance-ssh:v1:%d:%d:%s", owner, id, hash)
}

type SSHPassword struct {
	plaintext string
	hash      string
	aead      cipher.AEAD
}

func PrepareSSHPassword(password string) (SSHPassword, error) {
	if password == "" {
		var err error
		password, err = utils.GenerateInstanceSSHPassword()
		if err != nil {
			return SSHPassword{}, err
		}
	}
	hash, err := utils.HashInstanceSSHPassword(password)
	if err != nil {
		return SSHPassword{}, err
	}
	aead, err := sshPasswordCipher()
	if err != nil {
		return SSHPassword{}, err
	}
	return SSHPassword{password, hash, aead}, nil
}

func (p SSHPassword) InitialPassword() string { return p.plaintext }
func (p SSHPassword) CanReveal() bool         { return p.aead != nil }

func (p SSHPassword) seal(owner, id uint) []byte {
	if !p.CanReveal() {
		return nil
	}
	return p.aead.Seal(nil, nil, []byte(p.plaintext), passwordContext(owner, id, p.hash))
}

func (p SSHPassword) createRecord(db *gorm.DB, inst *instanceModel.Instance) error {
	return db.Transaction(func(tx *gorm.DB) error {
		inst.SshPasswordHash = p.hash
		if err := tx.Create(inst).Error; err != nil || !p.CanReveal() {
			return err
		}
		encrypted := p.seal(uint(*inst.UserId), inst.ID)
		return tx.Model(inst).UpdateColumn("ssh_password_ciphertext", encrypted).Error
	})
}

var (
	ErrSSHAuthMode         = errors.New("SSH 登录方式无效")
	ErrSSHPasswordRequired = errors.New("请先设置 SSH 密码，再启用密码登录")
)

// UpdateSSHCredentials changes only the supplied fields. A nil password leaves
// the stored hash and encrypted copy untouched.
func (*InstanceService) UpdateSSHCredentials(ctx context.Context, id, userID uint, mode string, password *SSHPassword) (string, error) {
	if userID == 0 || id == 0 {
		return "", gorm.ErrRecordNotFound
	}
	if (mode != "" || password == nil) && !instanceModel.ValidSSHAuthMode(mode) {
		return "", ErrSSHAuthMode
	}
	var effective string
	err := global.GVA_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var inst instanceModel.Instance
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("ssh_auth_mode", "ssh_password_hash").
			Where("id = ? AND user_id = ?", id, userID).First(&inst).Error; err != nil {
			return err
		}
		effective = instanceModel.EffectiveSSHAuthMode(inst.SshAuthMode)
		updates := map[string]any{}
		if mode != "" {
			if mode != instanceModel.SSHAuthKey && password == nil && inst.SshPasswordHash == "" {
				return ErrSSHPasswordRequired
			}
			effective = mode
			updates["ssh_auth_mode"] = mode
			// Revoke old sessions even when the user switches back before the next recheck.
			if mode != instanceModel.EffectiveSSHAuthMode(inst.SshAuthMode) {
				updates["ssh_auth_version"] = gorm.Expr("COALESCE(ssh_auth_version, 0) + 1")
			}
		}
		if password != nil {
			updates["ssh_password_hash"] = password.hash
			updates["ssh_password_ciphertext"] = password.seal(userID, id)
		}
		return tx.Model(&instanceModel.Instance{}).Where("id = ? AND user_id = ?", id, userID).Updates(updates).Error
	})
	return effective, err
}

func (*InstanceService) RevealSSHPassword(ctx context.Context, id, userID uint) (string, error) {
	var inst instanceModel.Instance
	err := global.GVA_DB.WithContext(ctx).Select("ssh_password_hash", "ssh_password_ciphertext").
		Where("id = ? AND user_id = ?", id, userID).First(&inst).Error
	if err != nil {
		return "", err
	}
	aead, err := sshPasswordCipher()
	if err != nil || aead == nil || len(inst.SshPasswordCiphertext) == 0 {
		return "", errSSHPasswordKey
	}
	password, err := aead.Open(nil, nil, inst.SshPasswordCiphertext, passwordContext(userID, id, inst.SshPasswordHash))
	if err != nil {
		return "", errSSHPasswordKey
	}
	return string(password), nil
}
