package instance

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/ssh"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (InstanceApi) SSHKeys(c *gin.Context) {
	claims := utils.GetUserInfo(c)
	if !claims.CanManageSSH() {
		response.NoPermission(c)
		return
	}
	owner := claims.BaseClaims.ID
	db := global.GVA_DB.WithContext(c.Request.Context())
	switch c.Request.Method {
	case http.MethodGet:
		var keys []instance.SSHKey
		if db.Where("owner_id = ?", owner).Order("id").Find(&keys).Error != nil {
			response.FailWithMessage("无法读取个人公钥", c)
			return
		}
		response.OkWithData(keys, c)
	case http.MethodPost:
		var body struct {
			PublicKey string `json:"publicKey" binding:"required,max=8192"`
		}
		if c.ShouldBindJSON(&body) != nil {
			response.FailWithMessage("请输入 OpenSSH 公钥", c)
			return
		}
		line := strings.TrimSpace(body.PublicKey)
		key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil || strings.ContainsAny(line, "\r\n") || len(options) != 0 || len(bytes.TrimSpace(rest)) != 0 ||
			!strings.HasPrefix(line, key.Type()+" ") || strings.Contains(key.Type(), "-cert-") || key.Type() == ssh.KeyAlgoDSA {
			response.FailWithMessage("请粘贴单行 OpenSSH 公钥，不含选项或证书", c)
			return
		}
		row := instance.SSHKey{OwnerID: owner, AccountUUID: claims.UUID, AuthorityID: claims.AuthorityId, ComputeRole: claims.ComputeRole, SessionVersion: claims.SessionVersion,
			Fingerprint: ssh.FingerprintSHA256(key)}
		// Serialize registration with grant revocation. Middleware may have
		// validated the request before a concurrent suspension committed.
		if err := db.Transaction(func(tx *gorm.DB) error {
			var account system.SysUser
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND uuid = ?", owner, claims.UUID).First(&account).Error; err != nil {
				return err
			}
			if !account.ComputeAccessEnabled() || account.AuthorityId != claims.AuthorityId ||
				account.ComputeRole != claims.ComputeRole || account.SessionVersion != claims.SessionVersion {
				return utils.ErrMedAIAccessChanged
			}
			return tx.Create(&row).Error
		}); err != nil {
			response.FailWithMessage("登记失败，请检查公钥是否已登记", c)
			return
		}
		c.Set("auditID", row.ID)
		response.OkWithData(row, c)
	case http.MethodDelete:
		var body struct {
			ID uint `json:"id" binding:"required"`
		}
		if c.ShouldBindJSON(&body) != nil {
			response.FailWithMessage("请选择个人公钥", c)
			return
		}
		c.Set("auditID", body.ID)
		result := db.Where("owner_id = ? AND id = ?", owner, body.ID).Delete(&instance.SSHKey{})
		if result.Error != nil {
			response.FailWithMessage("撤销失败", c)
			return
		}
		if result.RowsAffected != 1 {
			response.NoPermission(c)
			return
		}
		response.Ok(c)
	}
}
