package instance

import (
	"errors"
	"net/http"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	svc "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) GPUUsage(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	claims := utils.GetUserInfo(c)
	if claims == nil || claims.BaseClaims.ID == 0 {
		response.NoPermission(c)
		return
	}
	viewer := claims.BaseClaims.ID
	admin := claims.AuthorityId == system.MedAIAdminAuthority
	db := global.GVA_DB.WithContext(c.Request.Context())
	var account system.SysUser
	if (!admin && !claims.IsSelfServiceMember()) || db.Select("id", "external_sub").Where("id = ? AND authority_id = ? AND enable = 1", viewer, claims.AuthorityId).First(&account).Error != nil {
		response.NoPermission(c)
		return
	}
	if c.Request.Method == http.MethodPost {
		if !admin {
			response.NoPermission(c)
			return
		}
		var body struct {
			model.GPUReportGrant
			Scope string `json:"scope"`
			Grant *bool  `json:"grant"`
		}
		if c.ShouldBindJSON(&body) != nil || body.Grant == nil {
			response.FailWithMessage("授权更新失败，请核对教师与成员的有效账号 ID", c)
			return
		}
		c.Set("auditID", body.ViewerID)
		c.Set("auditOwnerID", body.OwnerID)
		if svc.SetViewerGrant(db, viewer, body.GPUReportGrant, *body.Grant, c.Writer.Header().Get("X-Request-ID"), body.Scope) != nil {
			response.FailWithMessage("授权更新失败，请核对教师与成员的有效账号 ID", c)
			return
		}
		c.Set("reportAuditRecorded", true)
		response.Ok(c)
		return
	}
	var query struct {
		Direction string `form:"direction" binding:"max=128"`
		Workspace uint   `form:"workspaceId"`
		Mentor    bool   `form:"mentor"`
		Owner     uint   `form:"ownerId"`
		Node      uint   `form:"nodeId"`
		Device    string `form:"device" binding:"max=80"`
		Export    bool   `form:"export"`
	}
	if c.ShouldBindQuery(&query) != nil {
		response.FailWithMessage("筛选条件无效", c)
		return
	}
	from, to, err := svc.GPUUsageWindow(c.DefaultQuery("period", "week"), c.Query("from"), c.Query("to"), time.Now())
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	filter := svc.UsageFilter{Direction: query.Direction, Viewer: viewer, Admin: admin, Owner: query.Owner, Node: query.Node, Device: query.Device, From: from, To: to}
	if query.Workspace != 0 && (account.ExternalSub == nil || admin) {
		response.NoPermission(c)
		return
	}
	if !admin && account.ExternalSub != nil {
		var grants int64
		if db.Model(&model.GPUReportGrant{}).Where("viewer_id = ?", viewer).Count(&grants).Error != nil {
			response.NoPermission(c)
			return
		}
		filter.Subjects = []string{}
		if grants > 0 || query.Workspace != 0 {
			filter.Subjects, filter.Workspace, err = utils.PulseReportScope(c.Request.Context(), *account.ExternalSub, query.Workspace)
			if err != nil {
				response.NoPermission(c)
				return
			}
		}
	}
	report, err := svc.GPUUsageReport(db, filter)
	if (query.Mentor || query.Workspace != 0) && len(report.Owners) < 2 {
		response.NoPermission(c)
		return
	}
	if errors.Is(err, svc.ErrGPUReportDenied) {
		response.NoPermission(c)
		return
	}
	if err != nil {
		response.FailWithMessage("GPU 用量查询失败", c)
		return
	}
	if admin && query.Owner == 0 {
		now := time.Now()
		nodes, err := svc.GPUInventory(c.Request.Context())
		if err != nil {
			report.Rows = append(report.Rows, svc.GPUUsageRow{Kind: "实时库存", Status: "待核", Start: now, End: now})
		}
		for _, node := range nodes {
			if query.Node != 0 && query.Node != node.ID {
				continue
			}
			if len(node.Cards) == 0 && node.Count > 0 && query.Device == "" {
				report.Rows = append(report.Rows, svc.GPUUsageRow{Kind: "实时库存", Status: "待核", NodeID: node.ID, Start: now, End: now})
			}
			for _, card := range node.Cards {
				if query.Device != "" && card.UUID != query.Device {
					continue
				}
				status := card.State
				switch status {
				case "available":
					status = "可分配"
				case "unknown":
					status = "待核"
				case "external":
					status = "外部占用"
				case "unhealthy":
					status = "异常"
				case "allocated", "occupied":
					status = "在用"
				}
				report.Rows = append(report.Rows, svc.GPUUsageRow{Kind: "实时库存", Status: status, NodeID: node.ID, Device: card.UUID, Cards: 1, Start: now, End: now})
			}
		}
	}
	if query.Export {
		c.Header("Content-Disposition", "attachment; filename=gpu-usage.csv")
		c.Data(http.StatusOK, "text/csv; charset=utf-8", report.CSV())
		return
	}
	report.LoadReservations(c.Request.Context(), filter)
	response.OkWithData(report, c)
}
