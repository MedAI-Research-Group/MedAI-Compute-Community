package system

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

var (
	ssoCodePattern     = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	ssoUsernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{2,31}$`)
	ssoSubjectPattern  = regexp.MustCompile(`^medai-pulse:user:[1-9][0-9]{0,18}$`)
	ssoUserLock        sync.Mutex
	ssoVerifier        = &http.Client{
		Timeout:       time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

type pulseIdentity struct {
	WorkspaceID    int64  `json:"workspace_id"`
	Sub            string `json:"sub"`
	UserID         int64  `json:"user_id"`
	Username       string `json:"username"`
	Name           string `json:"name"`
	ComputeRole    string `json:"compute_role"`
	SessionVersion uint64 `json:"session_version"`
	Active         bool   `json:"active"`
}

func (b *BaseApi) ExchangeMedAIPulseSSO(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var input struct {
		Code string `json:"code"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	if err := c.ShouldBindJSON(&input); err != nil || !ssoCodePattern.MatchString(input.Code) {
		c.JSON(http.StatusUnauthorized, gin.H{"code": response.ERROR, "msg": "免登链接无效、已过期或已使用，请从 MedAI-Pulse 重新打开算力平台。"})
		return
	}

	verifyURL := os.Getenv("MEDAI_PULSE_SSO_VERIFY_URL")
	secret := os.Getenv("MEDAI_PULSE_SSO_SECRET")
	if verifyURL == "" || len(strings.TrimSpace(secret)) < 32 {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": response.ERROR, "msg": "算力平台免登尚未启用。"})
		return
	}
	body, _ := json.Marshal(input)
	request, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, verifyURL, bytes.NewReader(body))
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": response.ERROR, "msg": "算力平台免登配置无效。"})
		return
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-MedAI-SSO-Secret", secret)

	// Keep verification and account changes ordered with incoming revocations.
	ssoUserLock.Lock()
	defer ssoUserLock.Unlock()
	identity, status := verifyMedAIPulseIdentity(request)
	if status != http.StatusOK {
		message := "暂时无法验证免登请求，请稍后重试。"
		if status == http.StatusUnauthorized {
			message = "免登链接无效、已过期或已使用，请从 MedAI-Pulse 重新打开算力平台。"
		}
		c.JSON(status, gin.H{"code": response.ERROR, "msg": message})
		return
	}
	var user system.SysUser
	err = global.GVA_DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		err := tx.Where("external_sub = ?", identity.Sub).First(&user).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			username, err := availableSSOUsername(tx, identity)
			if err != nil {
				return err
			}
			var random [32]byte
			if _, err := rand.Read(random[:]); err != nil {
				return err
			}
			hash, err := bcrypt.GenerateFromPassword([]byte(base64.RawURLEncoding.EncodeToString(random[:])), bcrypt.DefaultCost)
			if err != nil {
				return err
			}
			// Only a new, versioned binding receives self-service access.
			role := "readonly"
			if identity.SessionVersion > 0 {
				role = "member"
			}
			var authority system.SysAuthority
			if err := tx.First(&authority, "authority_id = ?", system.MedAIAuthority(role)).Error; err != nil {
				return err
			}
			user = system.SysUser{
				UUID: uuid.New(), Username: username, NickName: identity.Name, ExternalSub: &identity.Sub,
				Password: string(hash), Enable: 1, ComputeRole: role, SessionVersion: identity.SessionVersion,
				AuthorityId: authority.AuthorityId, Authorities: []system.SysAuthority{authority},
			}
			if err := tx.Omit("Authorities.*").Create(&user).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			if err := utils.MigrateSSHGrant(tx, &user); err != nil {
				return err
			}
			if user.ComputeRole == "" && (user.AuthorityId == system.MedAILegacyAuthority || user.AuthorityId == system.MedAIMemberAuthority) {
				if err := restoreLegacyReadOnly(tx, &user); err != nil {
					return err
				}
			}
			if user.Enable != 1 || system.MedAIAuthority(user.ComputeRole) != user.AuthorityId || user.AuthorityId == 0 {
				return utils.ErrMedAIAccessChanged
			}
			user.NickName = identity.Name
			if err := tx.Model(&user).Update("nick_name", user.NickName).Error; err != nil {
				return err
			}
		}
		if err := utils.StorePulseGrant(tx, &user, identity.SessionVersion, true); err != nil {
			return err
		}
		if err := tx.Preload("Authority").Preload("Authorities").First(&user, user.ID).Error; err != nil {
			return err
		}
		// An allocation can precede the first training launch. Use only the
		// workspace from the verified identity and the post-grant UUID.
		if identity.WorkspaceID > 0 && user.ComputeRole == "member" {
			var binding instance.ResearchBinding
			workspace := strconv.FormatInt(identity.WorkspaceID, 10)
			if err := tx.Where("owner_uuid = ?", user.UUID.String()).Limit(1).Find(&binding).Error; err != nil {
				return err
			}
			if binding.WorkspaceID != workspace {
				return tx.Save(&instance.ResearchBinding{OwnerUUID: user.UUID.String(), WorkspaceID: workspace}).Error
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, utils.ErrMedAIAccessChanged) {
			c.JSON(http.StatusUnauthorized, gin.H{"code": response.ERROR, "msg": "算力账号已停用或授权已变更"})
			return
		}
		global.GVA_LOG.Error("同步免登算力账号失败", zap.Error(err))
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": response.ERROR, "msg": "暂时无法同步算力账号，请稍后重试。"})
		return
	}
	b.TokenNext(c, user)
}

// A verified identity can recover historical read access. Neither the old
// authority number nor the Pulse role proves a local self-service grant.
func restoreLegacyReadOnly(tx *gorm.DB, user *system.SysUser) error {
	result := tx.Model(user).Where("uuid = ? AND compute_role = ? AND enable = 1 AND authority_id = ?", user.UUID, "", user.AuthorityId).
		Updates(map[string]any{"compute_role": "readonly", "authority_id": system.MedAILegacyAuthority, "uuid": uuid.New()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return utils.ErrMedAIAccessChanged
	}
	if err := tx.Where("sys_user_id = ?", user.ID).Delete(&system.SysUserAuthority{}).Error; err != nil {
		return err
	}
	return tx.Create(&system.SysUserAuthority{SysUserId: user.ID, SysAuthorityAuthorityId: system.MedAILegacyAuthority}).Error
}

func verifyMedAIPulseIdentity(request *http.Request) (pulseIdentity, int) {
	var identity pulseIdentity
	upstream, err := ssoVerifier.Do(request)
	if err != nil {
		return identity, http.StatusBadGateway
	}
	defer upstream.Body.Close()
	if upstream.StatusCode == http.StatusUnauthorized {
		return identity, http.StatusUnauthorized
	}
	if upstream.StatusCode != http.StatusOK ||
		json.NewDecoder(io.LimitReader(upstream.Body, 16384)).Decode(&identity) != nil {
		return identity, http.StatusBadGateway
	}
	if !identity.Active || (identity.ComputeRole == "member" && identity.SessionVersion == 0) || system.MedAIAuthority(identity.ComputeRole) == 0 || identity.UserID <= 0 ||
		identity.Sub != fmt.Sprintf("medai-pulse:user:%d", identity.UserID) ||
		!ssoUsernamePattern.MatchString(identity.Username) || strings.TrimSpace(identity.Name) == "" {
		return identity, http.StatusUnauthorized
	}
	return identity, http.StatusOK
}

func availableSSOUsername(tx *gorm.DB, identity pulseIdentity) (string, error) {
	candidate := identity.Username
	for attempt := 0; attempt < 100; attempt++ {
		var count int64
		if err := tx.Unscoped().Model(&system.SysUser{}).Where("LOWER(username) = ?", strings.ToLower(candidate)).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return candidate, nil
		}
		if attempt == 0 {
			candidate = "mp_" + identity.Username
		} else {
			candidate = fmt.Sprintf("mp_%d_%d_%s", identity.UserID, attempt, identity.Username)
		}
	}
	return "", errors.New("could not allocate a compute username")
}

func (b *BaseApi) SyncMedAIPulseUser(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	secret := os.Getenv("MEDAI_PULSE_SSO_SECRET")
	provided := sha256.Sum256([]byte(c.GetHeader("X-MedAI-SSO-Secret")))
	expected := sha256.Sum256([]byte(secret))
	if len(strings.TrimSpace(secret)) < 32 || subtle.ConstantTimeCompare(provided[:], expected[:]) != 1 {
		c.JSON(http.StatusForbidden, gin.H{"code": response.ERROR, "msg": "未获授权"})
		return
	}
	var input struct {
		Sub            string  `json:"sub"`
		Active         *bool   `json:"active"`
		ComputeRole    string  `json:"compute_role"`
		SessionVersion *uint64 `json:"session_version"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": response.ERROR, "msg": "无效的账号同步请求"})
		return
	}
	authorityID := system.MedAIAuthority(input.ComputeRole)
	if !ssoSubjectPattern.MatchString(input.Sub) || input.Active == nil || authorityID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"code": response.ERROR, "msg": "无效的账号同步请求"})
		return
	}
	ssoUserLock.Lock()
	defer ssoUserLock.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 2*time.Second)
	defer cancel()
	err := global.GVA_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var user system.SysUser
		err := tx.Where("external_sub = ?", input.Sub).First(&user).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := utils.MigrateSSHGrant(tx, &user); err != nil {
			return err
		}
		version := user.SessionVersion
		if input.SessionVersion != nil {
			version = *input.SessionVersion
			if version < user.SessionVersion {
				return nil
			}
		}
		// A push must advance the version to supersede a suspension.
		// A fresh ticket exchange can independently confirm reactivation.
		if *input.Active && user.PulseDisabled && version == user.SessionVersion {
			return nil
		}
		return utils.StorePulseGrant(tx, &user, version, *input.Active)
	})
	if err != nil {
		global.GVA_LOG.Error("更新免登算力账号状态失败", zap.Error(err))
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": response.ERROR, "msg": "账号同步暂不可用"})
		return
	}
	response.Ok(c)
}
