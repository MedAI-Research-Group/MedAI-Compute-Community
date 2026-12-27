package instance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
)

type noticeClient struct {
	base   string
	client *http.Client
}

var feishuClient = noticeClient{"https://open.feishu.cn/open-apis", &http.Client{
	Timeout:       4 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}}

type feishuReply struct {
	Code   *int   `json:"code"`
	Token  string `json:"access_token"`
	Tenant string `json:"tenant_access_token"`
	Data   struct {
		OpenID    string `json:"open_id"`
		MessageID string `json:"message_id"`
	} `json:"data"`
}

func (f noticeClient) call(ctx context.Context, path, token string, body map[string]string) (feishuReply, error) {
	var result feishuReply
	method := http.MethodGet
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, f.base+path, reader)
	if err != nil {
		return result, errNotice
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return result, errNotice
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 32768)).Decode(&result) != nil || result.Code == nil || *result.Code != 0 {
		return result, errNotice
	}
	return result, nil
}

func (f noticeClient) identity(ctx context.Context, cfg noticeConfig, code, verifier string) (string, error) {
	grant, err := f.call(ctx, "/authen/v2/oauth/token", "", map[string]string{"grant_type": "authorization_code", "client_id": cfg.App, "client_secret": cfg.Secret, "code": code, "code_verifier": verifier, "redirect_uri": cfg.Site})
	if err != nil || grant.Token == "" {
		return "", errNotice
	}
	user, err := f.call(ctx, "/authen/v1/user_info", grant.Token, nil)
	if err != nil || user.Data.OpenID == "" {
		return "", errNotice
	}
	return user.Data.OpenID, nil
}

func DeliverNotices(ctx context.Context) error { return feishuClient.deliver(ctx) }

const noticeAttempts = 3

var trainingLabels = map[string]string{"success": "成功", "failed": "失败", "interrupted": "中断", "cancelled": "取消"}

// A conditional lease prevents parallel workers from sending the same event.
// Recovered jobs reuse the original Feishu UUID even after an ambiguous timeout.
func (f noticeClient) deliver(ctx context.Context) error {
	db := global.GVA_DB.WithContext(ctx)
	var jobs []model.Notice
	if err := db.Omit("message").Where("status IN ? AND next_at <= ?", []string{"pending", "retry", "sending"}, db.NowFunc()).Order("next_at").Limit(32).Find(&jobs).Error; err != nil {
		return err
	}
	for _, n := range jobs {
		q := db.Model(&model.Notice{}).Where("id = ? AND status = ? AND attempts = ? AND next_at <= ?", n.ID, n.Status, n.Attempts, db.NowFunc())
		if n.Attempts >= noticeAttempts {
			if err := q.Updates(map[string]any{"status": "failed", "next_at": nil}).Error; err != nil {
				return err
			}
			continue
		}
		n.Attempts++
		claim := q.Updates(map[string]any{"status": "sending", "attempts": n.Attempts, "next_at": db.NowFunc().Add(time.Minute)})
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected != 1 {
			continue
		}
		status, reason := f.send(ctx, n)
		var next *time.Time
		if status == "retry" {
			if n.Attempts == noticeAttempts {
				status = "failed"
			} else {
				at := db.NowFunc().Add(time.Duration(n.Attempts) * time.Minute)
				next = &at
			}
		}
		if err := db.Model(&model.Notice{}).Where("id = ? AND status = ? AND attempts = ?", n.ID, "sending", n.Attempts).Updates(map[string]any{"status": status, "next_at": next, "reason": reason}).Error; err != nil {
			return err
		}
	}
	return nil
}

func (f noticeClient) send(ctx context.Context, n model.Notice) (string, string) {
	cfg := feishuConfig()
	db := global.GVA_DB.WithContext(ctx)
	if cfg.App == "" {
		return "retry", "渠道未配置"
	}
	rev, err := channelEnabled(db, cfg)
	if err != nil {
		return "retry", "无法读取渠道"
	}
	if rev == "" || rev != n.ChannelID || noticeLabels[n.Kind] == "" {
		return "cancelled", "渠道或事件已变更"
	}
	var b model.NoticeBinding
	if err := db.Where("owner_id = ? AND revision = ? AND app_id = ?", n.OwnerID, n.BindingID, cfg.App).Limit(1).Find(&b).Error; err != nil {
		return "retry", "无法读取订阅"
	}
	if !subscribed(b, n.Kind) {
		return "cancelled", "已解绑或退订"
	}
	token, err := f.call(ctx, "/auth/v3/tenant_access_token/internal", "", map[string]string{"app_id": cfg.App, "app_secret": cfg.Secret})
	if err != nil || token.Tenant == "" {
		return "retry", "飞书应用认证失败"
	}
	claims := request.CustomClaims{BaseClaims: request.BaseClaims{ID: n.OwnerID, UUID: b.AccountUUID, AuthorityId: b.AuthorityID, ComputeRole: b.ComputeRole, SessionVersion: b.SessionVersion}}
	if err = utils.ValidateComputeSession(ctx, &claims); err != nil {
		if errors.Is(err, utils.ErrMedAIAccessUnavailable) {
			return "retry", "无法核验账号权限"
		}
		if db.Where("owner_id = ? AND revision = ?", n.OwnerID, n.BindingID).Delete(&model.NoticeBinding{}).Error != nil {
			return "retry", "无法撤销绑定"
		}
		return "cancelled", "账号权限已变更"
	}
	label, link := noticeLabels[n.Kind], cfg.Site+"#/layout/instance"
	if n.Kind == "training" && n.TrainingID != 0 {
		var run model.TrainingRun
		if err := db.Select("id", "run", "status").Where("id = ? AND owner_id = ? AND owner_uuid = ? AND session_version = ? AND finished_at IS NOT NULL",
			n.TrainingID, n.OwnerID, b.AccountUUID.String(), b.SessionVersion).Limit(1).Find(&run).Error; err != nil {
			return "retry", "无法核验训练结果"
		}
		if run.ID == 0 || noticeEvent(run.Run) != n.Event || trainingLabels[run.Status] == "" {
			return "cancelled", "训练记录或授权已变更"
		}
		label = fmt.Sprintf("训练 #%d %s", run.ID, trainingLabels[run.Status])
		link += fmt.Sprintf("?training=%d", run.ID)
	}
	// Recheck consent after network calls, including unsubscription and channel rotation.
	var count int64
	if err = db.Model(&model.Notice{}).Where("id = ? AND status = ? AND attempts = ?", n.ID, "sending", n.Attempts).
		Where("EXISTS (?)", db.Model(&model.NoticeBinding{}).Select("1").Where("owner_id = ? AND revision = ?", n.OwnerID, n.BindingID)).
		Where("EXISTS (?)", db.Model(&model.NoticeChannel{}).Select("1").Where("id = 1 AND enabled = ? AND revision = ?", true, n.ChannelID)).Count(&count).Error; err != nil {
		return "retry", "无法核验订阅"
	}
	if count != 1 {
		return "cancelled", "授权已变更"
	}
	// Do not interpolate messages, event keys, user names or provider errors.
	content, _ := json.Marshal(map[string]string{"text": "MedAI · " + label + "\n" + n.CreatedAt.Format(time.RFC3339) + "\n请登录实例管理查看并处理 " + link})
	sent, err := f.call(ctx, "/im/v1/messages?receive_id_type=open_id", token.Tenant, map[string]string{"receive_id": *b.OpenID, "msg_type": "text", "content": string(content), "uuid": n.DeliveryID})
	if err != nil || sent.Data.MessageID == "" {
		return "retry", "飞书未确认送达"
	}
	return "sent", ""
}
