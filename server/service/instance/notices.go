package instance

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/google/uuid"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var noticeLabels = map[string]string{
	"idle": "闲置提醒", "timer": "定时关机", "training": "训练状态更新", "queue": "排队与领取", "expiry": "到期提醒", "approval": "审批更新", "reservation": "预约更新",
}

type noticeConfig struct{ App, Secret, Site string }

func feishuConfig() noticeConfig {
	cfg := noticeConfig{os.Getenv("MEDAI_FEISHU_APP_ID"), os.Getenv("MEDAI_FEISHU_APP_SECRET"), strings.TrimRight(os.Getenv("MEDAI_COMPUTE_URL"), "/") + "/"}
	u, err := url.Parse(cfg.Site)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || cfg.Secret == "" || cfg.App == "" {
		return noticeConfig{}
	}
	return cfg
}

func channelEnabled(db *gorm.DB, cfg noticeConfig) (string, error) {
	var ch model.NoticeChannel
	err := db.Where("id = 1").Limit(1).Find(&ch).Error
	if err != nil || cfg.App == "" || !ch.Enabled || ch.AppID != cfg.App {
		return "", err
	}
	return ch.Revision, nil
}

func subscribed(b model.NoticeBinding, kind string) bool {
	return b.OpenID != nil && slices.Contains(strings.Split(b.Kinds, ","), kind)
}

func noticeEvent(key string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

// Notify never waits for the external provider. Only the owner sees message.
func Notify(ctx context.Context, owner uint, kind, key, message string) error {
	return notifyWithPreference(ctx, owner, kind, key, message, true, 0)
}

func notifyWithPreference(ctx context.Context, owner uint, kind, key, message string, external bool, trainingID uint) error {
	return notifyTx(global.GVA_DB.WithContext(ctx), owner, kind, key, message, external, trainingID)
}

func notifyTx(db *gorm.DB, owner uint, kind, key, message string, external bool, trainingID uint) error {
	if owner == 0 || noticeLabels[kind] == "" || key == "" {
		return errors.New("invalid notice")
	}
	n := model.Notice{OwnerID: owner, Kind: kind, Message: message, Event: noticeEvent(key), Status: "local", TrainingID: trainingID}
	cfg := feishuConfig()
	if rev, _ := channelEnabled(db, cfg); external && rev != "" {
		var b model.NoticeBinding
		if db.Where("owner_id = ? AND app_id = ?", owner, cfg.App).Limit(1).Find(&b).Error == nil && subscribed(b, kind) {
			now := db.NowFunc()
			n.Status, n.NextAt, n.DeliveryID, n.BindingID, n.ChannelID = "pending", &now, uuid.NewString(), b.Revision, rev
		}
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&n).Error
}

type NoticeInput struct {
	Action      string
	Enabled     bool
	Kinds       []string
	State, Code string
}
type NoticeInbox struct {
	Admin   bool           `json:"admin"`
	Enabled bool           `json:"enabled"`
	Ready   bool           `json:"ready"`
	Bound   bool           `json:"bound"`
	Kinds   []string       `json:"kinds"`
	Rows    []model.Notice `json:"rows"`
	Audit   []model.Notice `json:"audit,omitempty"`
}

func currentBinding(b model.NoticeBinding, c *request.CustomClaims, cfg noticeConfig) bool {
	return b.OwnerID == c.BaseClaims.ID && b.AccountUUID == c.UUID && b.AuthorityID == c.AuthorityId && b.SessionVersion == c.SessionVersion && b.ComputeRole == c.ComputeRole && b.AppID == cfg.App
}

func ListNotices(ctx context.Context, c *request.CustomClaims, before uint) (NoticeInbox, error) {
	db := global.GVA_DB.WithContext(ctx)
	cfg := feishuConfig()
	data := NoticeInbox{Admin: c.AuthorityId == system.MedAIAdminAuthority, Ready: cfg.App != "", Kinds: []string{}}
	rev, err := channelEnabled(db, cfg)
	if err != nil {
		return data, err
	}
	data.Enabled = rev != ""
	var b model.NoticeBinding
	if err = db.Where("owner_id = ?", c.BaseClaims.ID).Limit(1).Find(&b).Error; err != nil {
		return data, err
	}
	data.Bound = b.OpenID != nil && currentBinding(b, c, cfg)
	if data.Bound && b.Kinds != "" {
		data.Kinds = strings.Split(b.Kinds, ",")
	}
	q := db.Where("owner_id = ?", c.BaseClaims.ID)
	if before > 0 {
		q = q.Where("id < ?", before)
	}
	if err = q.Order("id desc").Limit(50).Find(&data.Rows).Error; err != nil {
		return data, err
	}
	if data.Admin {
		err = db.Select("id", "kind", "created_at", "status", "reason", "attempts", "next_at").Where("status <> ?", "local").Order("id desc").Limit(100).Find(&data.Audit).Error
	}
	return data, err
}

var errNotice = errors.New("通知设置无效或授权已过期")

func ChangeNotices(ctx context.Context, c *request.CustomClaims, in NoticeInput) (string, error) {
	return feishuClient.change(ctx, c, in)
}

func (f noticeClient) change(ctx context.Context, c *request.CustomClaims, in NoticeInput) (string, error) {
	owner := c.BaseClaims.ID
	db := global.GVA_DB.WithContext(ctx)
	cfg := feishuConfig()
	switch in.Action {
	case "channel":
		if c.AuthorityId != system.MedAIAdminAuthority || (in.Enabled && cfg.App == "") {
			return "", errNotice
		}
		ch := model.NoticeChannel{ID: 1, Enabled: in.Enabled, Revision: uuid.NewString(), AppID: cfg.App}
		return "", db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&ch).Error
	case "unbind":
		return "", db.Where("owner_id = ?", owner).Delete(&model.NoticeBinding{}).Error
	}
	rev, err := channelEnabled(db, cfg)
	if err != nil || rev == "" {
		return "", errNotice
	}
	var b model.NoticeBinding
	if err = db.Where("owner_id = ?", owner).Limit(1).Find(&b).Error; err != nil {
		return "", err
	}
	if in.Action == "start" {
		if currentBinding(b, c, cfg) && b.OpenID != nil {
			return "", errNotice
		}
		b = model.NoticeBinding{OwnerID: owner, AccountUUID: c.UUID, AuthorityID: c.AuthorityId, ComputeRole: c.ComputeRole, SessionVersion: c.SessionVersion, AppID: cfg.App, Revision: uuid.NewString(), State: uuid.NewString(), Verifier: oauth2.GenerateVerifier(), ExpiresAt: time.Now().Add(5 * time.Minute)}
		if err := db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&b).Error; err != nil {
			return "", err
		}
		params := url.Values{"client_id": {cfg.App}, "redirect_uri": {cfg.Site}, "response_type": {"code"}, "state": {b.State},
			"code_challenge": {oauth2.S256ChallengeFromVerifier(b.Verifier)}, "code_challenge_method": {"S256"}}
		return "https://accounts.feishu.cn/open-apis/authen/v1/authorize?" + params.Encode(), nil
	}
	if !currentBinding(b, c, cfg) {
		return "", errNotice
	}
	q := db.Model(&model.NoticeBinding{}).Where("owner_id = ? AND revision = ?", owner, b.Revision)
	switch in.Action {
	case "bind":
		if in.State == "" || in.State != b.State || in.Code == "" || time.Now().After(b.ExpiresAt) {
			return "", errNotice
		}
		// Consume the challenge before exchanging the short-lived authorization code.
		if q.Session(&gorm.Session{}).Where("state = ?", in.State).Updates(map[string]any{"state": "", "verifier": ""}).RowsAffected != 1 {
			return "", errNotice
		}
		id, err := f.identity(ctx, cfg, in.Code, b.Verifier)
		if err != nil || utils.ValidateComputeSession(ctx, c) != nil {
			return "", errNotice
		}
		if q.Update("open_id", id).RowsAffected != 1 {
			return "", errNotice
		}
		return "", nil
	case "subscribe":
		if b.OpenID == nil || len(in.Kinds) > len(noticeLabels) {
			return "", errNotice
		}
		for _, kind := range in.Kinds {
			if noticeLabels[kind] == "" {
				return "", errNotice
			}
		}
		return "", db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&model.NoticeBinding{}).Where("owner_id = ? AND revision = ?", owner, b.Revision).Update("kinds", strings.Join(in.Kinds, ",")).Error; err != nil {
				return err
			}
			jobs := tx.Model(&model.Notice{}).Where("owner_id = ? AND binding_id = ? AND status IN ?", owner, b.Revision, []string{"pending", "retry", "sending"})
			if len(in.Kinds) > 0 {
				jobs = jobs.Where("kind NOT IN ?", in.Kinds)
			}
			return jobs.Updates(map[string]any{"status": "cancelled", "next_at": nil, "reason": "已退订"}).Error
		})
	}
	return "", errNotice
}
