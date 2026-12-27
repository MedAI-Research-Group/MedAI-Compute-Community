package utils

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	systemReq "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var ErrMedAIAccessChanged = errors.New("课题组平台账号或权限已变化")
var ErrMedAIAccessUnavailable = errors.New("暂时无法核对课题组平台权限")

var medaiAccessClient = &http.Client{
	Timeout:       time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func ValidateComputeSession(ctx context.Context, claims *systemReq.CustomClaims) error {
	var user system.SysUser
	db := global.GVA_DB.WithContext(ctx)
	if db.Where("id = ? AND uuid = ? AND enable = 1", claims.BaseClaims.ID, claims.UUID).First(&user).Error != nil || user.AuthorityId != claims.AuthorityId {
		return ErrMedAIAccessChanged
	}
	if user.ExternalSub != nil {
		if err := ReconcileComputeGrant(ctx, &user); err != nil {
			return err
		}
	}
	if user.UUID != claims.UUID || user.AuthorityId != claims.AuthorityId || user.ComputeRole != claims.ComputeRole || user.SessionVersion != claims.SessionVersion || !user.ComputeAccessEnabled() {
		return ErrMedAIAccessChanged
	}
	return nil
}

// StorePulseGrant updates only identity state. Compare against the account
// observed before contacting Pulse so a delayed response cannot undo a newer
// suspension, session change or local appointment.
func StorePulseGrant(tx *gorm.DB, user *system.SysUser, version uint64, active bool) error {
	if version < user.SessionVersion {
		return ErrMedAIAccessChanged
	}
	if version == user.SessionVersion && user.PulseDisabled != active {
		return nil
	}
	result := tx.Model(user).Omit("Authority", "Authorities").
		Where("uuid = ? AND external_sub = ? AND enable = ? AND session_version = ? AND pulse_disabled = ?", user.UUID, user.ExternalSub, user.Enable, user.SessionVersion, user.PulseDisabled).
		Updates(map[string]any{"pulse_disabled": !active, "session_version": version, "uuid": uuid.New()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrMedAIAccessChanged
	}
	// Session rotations preserve personal keys. Suspension permanently revokes them.
	if !active {
		return tx.Where("owner_id = ?", user.ID).Delete(&instance.SSHKey{}).Error
	}
	return nil
}

// ReconcileComputeGrant retries on each linked login or access, including
// terminal and SSH rechecks. Only transport failures use the last local grant.
func ReconcileComputeGrant(ctx context.Context, user *system.SysUser) error {
	return reconcileGrant(ctx, user, false)
}

// RequireCurrentComputeGrant requires a current grant from the account's
// authority. Linked accounts cannot use offline fallback for unattended starts.
func RequireCurrentComputeGrant(ctx context.Context, user *system.SysUser) error {
	return reconcileGrant(ctx, user, true)
}

func reconcileGrant(ctx context.Context, user *system.SysUser, online bool) error {
	if user.ExternalSub == nil {
		// A local grant never follows a session change, even after reactivation.
		var current system.SysUser
		if user.ID == 0 || !user.HasLocalMemberGrant() || user.UUID == uuid.Nil ||
			global.GVA_DB.WithContext(ctx).Where("uuid = ? AND session_version = ?", user.UUID, user.SessionVersion).First(&current, user.ID).Error != nil ||
			!current.HasLocalMemberGrant() || !current.ComputeAccessEnabled() {
			return ErrMedAIAccessChanged
		}
		*user = current
		return nil
	}
	if *user.ExternalSub == "" || user.Enable != 1 {
		return ErrMedAIAccessChanged
	}
	if err := MigrateSSHGrant(global.GVA_DB.WithContext(ctx), user); err != nil {
		return err
	}
	err := refreshPulseGrant(ctx, user, nil)
	if err != nil && (online || !errors.Is(err, ErrMedAIAccessUnavailable)) {
		return err
	}
	// A sync or local disable may have committed while status was in flight.
	var current system.SysUser
	if err := global.GVA_DB.WithContext(ctx).First(&current, user.ID).Error; err != nil {
		return err
	}
	if !current.ComputeAccessEnabled() || current.ExternalSub == nil || *current.ExternalSub != *user.ExternalSub {
		return ErrMedAIAccessChanged
	}
	*user = current
	return nil
}

// MigrateSSHGrant preserves explicit grants before identity sync can rotate
// the UUID or advance the version. Never infer membership from authority 9002.
func MigrateSSHGrant(db *gorm.DB, user *system.SysUser) error {
	role := system.MedAIComputeRole(user.AuthorityId)
	if user.ComputeRole != "" || role == "" || user.ExternalSub == nil || *user.ExternalSub == "" || user.UUID == uuid.Nil {
		return nil
	}
	var key instance.SSHKey
	query := db.Where("owner_id = ? AND account_uuid = ? AND authority_id = ? AND compute_role = ? AND session_version > 0", user.ID, user.UUID, user.AuthorityId, role)
	if user.SessionVersion != 0 {
		query = query.Where("session_version = ?", user.SessionVersion)
	}
	err := query.Order("session_version DESC").First(&key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	result := db.Model(user).Omit("Authority", "Authorities").
		Where("uuid = ? AND compute_role = ? AND session_version = ? AND authority_id = ? AND external_sub = ?", user.UUID, "", user.SessionVersion, user.AuthorityId, user.ExternalSub).
		Updates(map[string]any{"compute_role": role, "session_version": key.SessionVersion})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrMedAIAccessChanged
	}
	return nil
}

// PulseResearchBinding uses the same authenticated status check as session
// validation. A launch cannot use an offline or previously cached assignment.
func PulseResearchBinding(ctx context.Context, user system.SysUser) (instance.ResearchBinding, error) {
	var binding instance.ResearchBinding
	if user.ExternalSub == nil || !user.ComputeAccessEnabled() || user.ComputeRole != "member" {
		return binding, ErrMedAIAccessChanged
	}
	err := refreshPulseGrant(ctx, &user, &binding)
	if err == nil && binding.WorkspaceID == "" {
		err = ErrMedAIAccessChanged
	}
	return binding, err
}

func requestPulseStatus(ctx context.Context, sub string, research bool) (*http.Response, error) {
	endpoint, err := url.Parse(os.Getenv("MEDAI_PULSE_SSO_VERIFY_URL"))
	secret := os.Getenv("MEDAI_PULSE_SSO_SECRET")
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") ||
		len(strings.TrimSpace(secret)) < 32 {
		return nil, ErrMedAIAccessUnavailable
	}
	endpoint.Path = path.Join("/", path.Dir(endpoint.Path), "status")
	endpoint.RawPath, endpoint.RawQuery, endpoint.Fragment = "", "", ""
	payload := map[string]any{"sub": sub}
	if research {
		payload["research"] = true
	}
	body, _ := json.Marshal(payload)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, ErrMedAIAccessUnavailable
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-MedAI-SSO-Secret", secret)
	return medaiAccessClient.Do(request)
}

// PulseGPUWorkspace checks current membership without synchronizing another
// user's grants, changing their session or rewriting historical allocations.
func PulseGPUWorkspace(ctx context.Context, sub string, version uint64) string {
	if sub == "" || version == 0 {
		return ""
	}
	reply, err := requestPulseStatus(ctx, sub, true)
	if err != nil {
		return ""
	}
	defer reply.Body.Close()
	var identity struct {
		Sub            string `json:"sub"`
		SessionVersion uint64 `json:"session_version"`
		Workspace      uint   `json:"workspace_id"`
		Active         *bool  `json:"active"`
	}
	if reply.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(reply.Body, 4096)).Decode(&identity) != nil ||
		identity.Sub != sub || identity.SessionVersion != version || identity.Workspace == 0 || (identity.Active != nil && !*identity.Active) {
		return ""
	}
	return strconv.FormatUint(uint64(identity.Workspace), 10)
}

func refreshPulseGrant(ctx context.Context, user *system.SysUser, binding *instance.ResearchBinding) error {
	reply, err := requestPulseStatus(ctx, *user.ExternalSub, binding != nil)
	if err != nil {
		return ErrMedAIAccessUnavailable
	}
	defer reply.Body.Close()
	if reply.StatusCode == http.StatusUnauthorized {
		if user.PulseDisabled {
			return ErrMedAIAccessChanged
		}
		return global.GVA_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return StorePulseGrant(tx, user, user.SessionVersion, false)
		})
	}
	var identity struct {
		Sub            string  `json:"sub"`
		SessionVersion *uint64 `json:"session_version"`
		Active         *bool   `json:"active"`
		Workspace      uint    `json:"workspace_id"`
		DirectionID    string  `json:"direction_id"`
		Direction      string  `json:"direction"`
	}
	if reply.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(reply.Body, 4096)).Decode(&identity) != nil ||
		identity.Sub != *user.ExternalSub {
		return ErrMedAIAccessUnavailable
	}
	active := identity.Active == nil || *identity.Active
	version := user.SessionVersion
	if identity.SessionVersion != nil {
		version = *identity.SessionVersion
	} else if active && version != 0 {
		return ErrMedAIAccessChanged
	}
	if active && user.SessionVersion == version {
		if user.PulseDisabled {
			return ErrMedAIAccessChanged
		}
		if binding != nil {
			if identity.Workspace == 0 || utf8.RuneCountInString(identity.Direction) > 128 || len(identity.DirectionID) > 128 || (identity.Direction == "") != (identity.DirectionID == "") {
				return ErrMedAIAccessChanged
			}
			*binding = instance.ResearchBinding{OwnerUUID: user.UUID.String(), WorkspaceID: strconv.FormatUint(uint64(identity.Workspace), 10), DirectionID: identity.DirectionID, Direction: identity.Direction}
		}
		return nil
	}
	return global.GVA_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return StorePulseGrant(tx, user, version, active)
	})
}

// PulseReportScope resolves current workspace membership on every report
// request. Only external subjects, never display names, can match a local grant.
func PulseReportScope(ctx context.Context, sub string, workspace uint) ([]string, uint, error) {
	endpoint, err := url.Parse(os.Getenv("MEDAI_PULSE_SSO_VERIFY_URL"))
	secret := os.Getenv("MEDAI_PULSE_SSO_SECRET")
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || len(strings.TrimSpace(secret)) < 32 {
		return nil, 0, ErrMedAIAccessUnavailable
	}
	endpoint.Path = path.Join("/", path.Dir(endpoint.Path), "report-scope")
	endpoint.RawPath, endpoint.RawQuery, endpoint.Fragment = "", "", ""
	body, _ := json.Marshal(map[string]any{"sub": sub, "workspace_id": workspace})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, 0, ErrMedAIAccessUnavailable
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-MedAI-SSO-Secret", secret)
	reply, err := medaiAccessClient.Do(request)
	if err != nil {
		return nil, 0, ErrMedAIAccessUnavailable
	}
	defer reply.Body.Close()
	var scope struct {
		Sub       string   `json:"sub"`
		Workspace uint     `json:"workspace_id"`
		Subjects  []string `json:"subjects"`
	}
	if reply.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(reply.Body, 1<<20)).Decode(&scope) != nil ||
		scope.Sub != sub || scope.Workspace == 0 || (workspace != 0 && scope.Workspace != workspace) || scope.Subjects == nil {
		return nil, 0, ErrMedAIAccessChanged
	}
	return scope.Subjects, scope.Workspace, nil
}
