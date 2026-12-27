package system

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupKey(token string) string {
	return fmt.Sprintf("first-password:%x", sha256.Sum256([]byte(token)))
}

// Only a successful exchange issues a session cookie here. Local login and
// automatic JWT renewal cannot extend this short, process-local grant.
func (b *BaseApi) ExchangeWithPasswordSetup(c *gin.Context) {
	b.ExchangeMedAIPulseSSO(c)
	if c.Writer.Status() != http.StatusOK {
		return
	}
	issued := http.Response{Header: c.Writer.Header()}
	for _, cookie := range issued.Cookies() {
		if cookie.HttpOnly && cookie.Value != "" && cookie.Name == utils.ComputeSessionCookieName() {
			global.BlackCache.Set(setupKey(cookie.Value), struct{}{}, 5*time.Minute)
		}
	}
}

func setupAccount(c *gin.Context) *gorm.DB {
	claims := utils.GetUserInfo(c)
	return global.GVA_DB.WithContext(c.Request.Context()).Model(&system.SysUser{}).
		Where("id = ? AND uuid = ? AND authority_id = ? AND enable = 1 AND external_sub <> ''", claims.BaseClaims.ID, claims.UUID, claims.AuthorityId)
}

func (b *BaseApi) LocalPasswordStatus(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var account struct {
		Username         string
		LocalPasswordSet bool
	}
	if setupAccount(c).Select("username", "local_password_set").Take(&account).Error != nil {
		response.NoPermission(c)
		return
	}
	_, fresh := global.BlackCache.Get(setupKey(utils.GetToken(c)))
	response.OkWithData(gin.H{"username": account.Username, "canSet": fresh && !account.LocalPasswordSet, "hasPassword": account.LocalPasswordSet}, c)
}

func (b *BaseApi) SetFirstLocalPassword(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if _, fresh := global.BlackCache.Get(setupKey(utils.GetToken(c))); !fresh {
		response.FailWithMessage("请从 MedAI-Pulse 重新进入算力平台，并在 5 分钟内设置密码。", c)
		return
	}
	var input struct {
		Username string
		Password string
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if c.ContentType() != "application/json" || c.ShouldBindJSON(&input) != nil || input.Username == "" {
		response.FailWithMessage("无效的密码设置请求", c)
		return
	}
	if utf8.RuneCountInString(strings.TrimSpace(input.Password)) < 8 || len(input.Password) > 72 {
		response.FailWithMessage("密码至少需要 8 个字符，最多 72 字节。", c)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
	if err != nil {
		response.FailWithMessage("设置密码失败", c)
		return
	}
	// Recheck account and setup state atomically. Never include the hash in SQL logs.
	result := setupAccount(c).Session(&gorm.Session{Logger: logger.Discard}).
		Where("username = ? AND local_password_set = ?", input.Username, false).
		Updates(map[string]any{"password": string(hash), "local_password_set": true})
	if result.Error != nil || result.RowsAffected != 1 {
		response.FailWithMessage("无法设置首次密码，请确认当前账号和密码设置状态。", c)
		return
	}
	response.OkWithMessage("算力登录密码已设置", c)
}
