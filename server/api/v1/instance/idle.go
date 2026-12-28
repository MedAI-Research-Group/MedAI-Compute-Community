package instance

import (
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/jumpbox"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"strconv"
	"time"
)

func (*InstanceApi) IdleStop(c *gin.Context) {
	if utils.GetUserID(c) == 0 || utils.GetUserAuthorityId(c) != system.MedAIAdminAuthority {
		response.NoPermission(c)
		return
	}
	var batch []instance.IdleTarget
	if c.ShouldBindJSON(&batch) != nil || len(batch) == 0 {
		response.FailWithMessage("请选择有效提醒", c)
		return
	}
	seen := map[uint]bool{}
	for _, target := range batch {
		if target.InstanceID == 0 || seen[target.InstanceID] || target.Round == "" {
			response.FailWithMessage("提醒编号缺失或实例重复", c)
			return
		}
		seen[target.InstanceID] = true
	}
	results := make([]instance.IdleOutcome, 0, len(batch))
	events := make([]system.ComputeEvent, 0, len(batch))
	for _, target := range batch {
		outcome := instance.StopIdle(c.Request.Context(), target)
		results = append(results, outcome)
		events = append(events, outcome.Event())
	}
	c.Set("idleEvents", events)
	response.OkWithData(results, c)
}

func (*InstanceApi) Idle(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx := c.Request.Context()
	owner := utils.GetUserID(c)
	admin := utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority
	if owner == 0 {
		response.NoPermission(c)
		return
	}
	switch c.Request.Method {
	case "PUT":
		if !admin {
			response.NoPermission(c)
			return
		}
		var p model.IdlePolicy
		if c.ShouldBindJSON(&p) != nil || instance.SetIdlePolicy(ctx, p) != nil {
			response.FailWithMessage("请填写 1 至 43200 分钟及豁免列表", c)
			return
		}
		response.Ok(c)
	case "POST":
		id, parseErr := strconv.ParseUint(c.Query("ID"), 10, 32)
		var body struct{ Round, Action string }
		if parseErr != nil || c.ShouldBindJSON(&body) != nil || id == 0 || body.Round == "" {
			response.FailWithMessage("提醒无效或已结束", c)
			return
		}
		if body.Action == "release" || body.Action == "stop" {
			if !utils.GetUserInfo(c).CanUsePersonalTools() {
				response.NoPermission(c)
				return
			}
			outcome := instance.MemberIdle(ctx, instance.IdleTarget{InstanceID: uint(id), Round: body.Round}, owner, body.Action == "release")
			c.Set("idleEvents", []system.ComputeEvent{outcome.Event()})
			response.OkWithData(outcome, c)
			return
		}
		if body.Action != "" {
			response.FailWithMessage("提醒无效或已结束", c)
			return
		}
		if err := instance.ConfirmIdle(ctx, uint(id), owner, body.Round, time.Now()); err != nil {
			if err == instance.ErrRenewalDenied {
				response.FailWithMessage(err.Error(), c)
				return
			}
			response.FailWithMessage("提醒无效或已结束", c)
			return
		}
		response.Ok(c)
	case "GET":
		admin = admin && c.Query("mine") != "true"
		if admin {
			owner = 0
		}
		p, rows, err := instance.IdleReports(ctx, owner, time.Now())
		if err != nil {
			response.FailWithMessage("无法读取使用记录", c)
			return
		}
		data := gin.H{"instances": rows}
		if admin {
			data["policy"] = p
			for i := range rows {
				login, err := jumpbox.LastSSHLogin(ctx, rows[i].InstanceID)
				if err != nil {
					response.FailWithMessage("无法核对登录记录", c)
					return
				}
				if login != nil {
					rows[i].LastSSHLogin = &login.CreatedAt
				}
			}
		}
		response.OkWithData(data, c)
	}
}
