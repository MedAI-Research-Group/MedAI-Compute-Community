package instance

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) GPUGrant(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	claims := utils.GetUserInfo(c)
	if claims == nil || claims.BaseClaims.ID == 0 || (!claims.IsSelfServiceMember() && claims.AuthorityId != system.MedAIAdminAuthority) {
		response.NoPermission(c)
		return
	}
	ctx := c.Request.Context()
	actor, admin := claims.BaseClaims.ID, claims.AuthorityId == system.MedAIAdminAuthority
	if c.Request.Method == http.MethodGet {
		report, err := instance.GPUGrantReport(ctx, actor, admin)
		if err != nil {
			response.FailWithMessage("无法核对授权和账号，请刷新后重试", c)
			return
		}
		response.OkWithData(report, c)
		return
	}
	var req instance.GrantRequest
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 32768))
	dec.DisallowUnknownFields()
	if c.Request.Method != http.MethodPost || dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		response.FailWithMessage("请核对申请字段", c)
		return
	}
	c.Set("quotaChange", req.Action)
	switch req.Action {
	case "approve", "reject", "revoke", "withdraw":
		c.Set("auditID", req.ID)
	case "grantReviewer", "revokeReviewer":
		c.Set("auditOwnerID", req.MemberID)
		c.Set("auditViewerID", req.TeacherID)
	}
	id, err := instance.UpdateGPUGrant(ctx, actor, admin, req)
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	c.Set("auditID", id)
	response.Ok(c)
}
