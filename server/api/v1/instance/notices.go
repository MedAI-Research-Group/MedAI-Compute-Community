package instance

import (
	"net/http"
	"strconv"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) Notices(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	claims := utils.GetUserInfo(c)
	if claims == nil || claims.BaseClaims.ID == 0 || (!claims.IsSelfServiceMember() && claims.AuthorityId != system.MedAIAdminAuthority) {
		response.NoPermission(c)
		return
	}
	ctx := c.Request.Context()
	switch c.Request.Method {
	case http.MethodGet:
		before, err := strconv.ParseUint(c.DefaultQuery("before", "0"), 10, 32)
		if err != nil {
			response.FailWithMessage("无效的分页参数", c)
			return
		}
		data, err := instance.ListNotices(ctx, claims, uint(before))
		if err != nil {
			response.FailWithMessage("无法读取通知", c)
			return
		}
		response.OkWithData(data, c)
	case http.MethodPost:
		var in instance.NoticeInput
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
		if c.ContentType() != "application/json" || c.ShouldBindJSON(&in) != nil {
			response.FailWithMessage("无效的通知设置", c)
			return
		}
		if in.Action == "channel" && claims.AuthorityId != system.MedAIAdminAuthority {
			response.NoPermission(c)
			return
		}
		link, err := instance.ChangeNotices(ctx, claims, in)
		if err != nil {
			response.FailWithMessage("设置失败，请核对飞书渠道、账号绑定或重新授权", c)
			return
		}
		response.OkWithData(gin.H{"authorize": link}, c)
	default:
		response.NoPermission(c)
	}
}
