package system

import (
	"encoding/json"
	"io"
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Only the fields in this projection can leave the server. In particular,
// journal cursors, process start ticks and container IDs stay private.
type accountEvent struct {
	At         int64  `json:"at"`
	Kind       string `json:"kind"`
	IP         string `json:"ip,omitempty"`
	PID        int    `json:"pid,omitempty"`
	UID        int    `json:"uid,omitempty"`
	Owner      string `json:"owner,omitempty"`
	Cards      string `json:"cards,omitempty"`
	Duration   int64  `json:"duration,omitempty"`
	InstanceID uint   `json:"instanceId,omitempty"`
}

type accountJob struct {
	PID   int   `json:"pid"`
	Card  int   `json:"card"`
	MiB   *int  `json:"mib"`
	Since int64 `json:"since"`
}

type accountHold struct {
	Card   string `json:"card"`
	Reason string `json:"reason"`
	Until  int64  `json:"until"`
}

type accountMetrics struct {
	At         int64         `json:"at"`
	Since      int64         `json:"since"`
	Sessions   []string      `json:"sessions"`
	Login      *accountEvent `json:"login"`
	CPU        *float64      `json:"cpu"`
	Memory     *int64        `json:"memory"`
	Disk       *int64        `json:"disk"`
	DiskAt     int64         `json:"diskAt"`
	GPUAt      int64         `json:"gpuAt"`
	GPUSeconds int64         `json:"gpuSeconds"`
	Issues     []string      `json:"issues"`
}

type accountSnapshot struct {
	accountMetrics
	Jobs    map[string]accountJob
	Cards   map[string]int
	Journal []accountEvent
	History []accountEvent
}

func (s accountSnapshot) card(uuid string) string {
	if i, ok := s.Cards[uuid]; ok {
		return strconv.Itoa(i)
	}
	return "未知"
}

func (s accountSnapshot) events(db *gorm.DB, account string) ([]accountEvent, error) {
	events := append(s.Journal, s.History...)
	var ids []int
	for _, e := range events {
		if e.UID >= 1000001 && e.UID <= 1999999 {
			ids = append(ids, e.UID)
		}
	}
	if len(ids) > 0 {
		var accounts []struct {
			UnixID      int
			NickName    string
			AccountUUID string
			UUID        string
			ExternalSub *string
		}
		err := db.Model(&model.RuntimeIdentity{}).
			Select("runtime_identities.unix_id, runtime_identities.account_uuid, u.nick_name, u.uuid, u.external_sub").
			Joins("JOIN sys_users u ON u.id = runtime_identities.owner_id AND u.deleted_at IS NULL").
			Where("runtime_identities.unix_id IN ?", ids).Scan(&accounts).Error
		if err != nil {
			return events, err
		}
		names := make(map[int]string)
		for _, a := range accounts {
			// Linked accounts have a stable subject even when their session UUID rotates.
			key := a.UUID
			if a.ExternalSub != nil && *a.ExternalSub != "" {
				key = uuid.NewSHA1(uuid.NameSpaceOID, []byte(*a.ExternalSub)).String()
			}
			if key != "" && key == a.AccountUUID {
				names[a.UnixID] = a.NickName
			}
		}
		for i := range events {
			events[i].Owner = names[events[i].UID]
		}
	}
	var changes []model.GPUSharingEvent
	// Before account attribution, only scj could create host reservations.
	owners := []string{account}
	if account == "scj" {
		owners = append(owners, "")
	}
	err := db.Where("host_account IN ? AND action IN ?", owners, []string{"host_request", "host_return", "host_release", "host_expired", "host_changed"}).
		Order("id DESC").Limit(300).Find(&changes).Error
	for _, e := range changes {
		events = append(events, accountEvent{At: e.CreatedAt.Unix(), Kind: e.Action, Cards: s.card(e.UUID), InstanceID: e.InstanceID})
	}
	return events, err
}

func (api *SystemApi) HostAccount(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	account := c.DefaultQuery("account", "scj")
	path := "/var/lib/medai-host-account/status.json"
	switch account {
	case "scj":
	case "ddf":
		path = "/var/lib/medai-host-account/ddf.json"
	default:
		response.FailWithMessage("未知服务器账号", c)
		return
	}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		response.OkWithData(gin.H{"available": false}, c)
		return
	}
	var snapshot accountSnapshot
	if err == nil {
		defer f.Close()
		err = json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&snapshot)
	}
	if err != nil || snapshot.At <= 0 {
		response.FailWithMessage("服务器账号采样暂不可用", c)
		return
	}
	db := global.GVA_DB.WithContext(c.Request.Context())
	now := time.Now()
	jobs := make([]accountJob, 0, len(snapshot.Jobs))
	if snapshot.GPUAt == snapshot.At {
		for _, job := range snapshot.Jobs {
			jobs = append(jobs, job)
		}
	}
	sort.Slice(jobs, func(i, j int) bool {
		if jobs[i].Card == jobs[j].Card {
			return jobs[i].PID < jobs[j].PID
		}
		return jobs[i].Card < jobs[j].Card
	})
	events, err := snapshot.events(db, account)
	if err != nil {
		snapshot.Issues = append(snapshot.Issues, "平台操作记录")
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].At > events[j].At })
	var holds []model.HostGPUHold
	reserved := make([]accountHold, 0)
	if err := db.Where("account = ?", account).Order("uuid").Find(&holds).Error; err != nil {
		snapshot.Issues = append(snapshot.Issues, "预留状态")
	} else {
		for _, h := range holds {
			item := accountHold{Card: snapshot.card(h.UUID), Reason: h.Reason}
			if h.Phase != "pending" && now.Sub(h.SampledAt) > 55*time.Second {
				item.Reason = "等待恢复显卡监测"
			} else if !h.Until.IsZero() {
				item.Until = h.Until.Unix()
			}
			reserved = append(reserved, item)
		}
	}
	response.OkWithData(gin.H{
		"available": true, "account": account, "metrics": snapshot.accountMetrics,
		"jobs": jobs, "holds": reserved, "events": events, "now": now.Unix(),
	}, c)
}
