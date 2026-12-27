package instance

import (
	"errors"
	"strconv"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) SwitchSpec(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	claims := utils.GetUserInfo(c)
	if claims == nil || claims.BaseClaims.ID == 0 || !claims.IsSelfServiceMember() && claims.AuthorityId != system.MedAIAdminAuthority {
		response.NoPermission(c)
		return
	}
	var req instance.SwitchRequest
	if c.ShouldBindJSON(&req) != nil {
		response.FailWithMessage("请指定实例、目标规格和切换操作", c)
		return
	}
	c.Set("auditID", req.InstanceID)
	if c.Query("ID") != "" && c.Query("ID") != strconv.FormatUint(uint64(req.InstanceID), 10) {
		response.FailWithMessage("请指定实例、目标规格和切换操作", c)
		return
	}
	if req.Force && req.Action == "confirm" {
		c.Set("forceSwitch", true)
	}
	preview, err := instance.SwitchSpec(c.Request.Context(), claims.BaseClaims.ID, claims.AuthorityId, req)
	if err != nil {
		if errors.Is(err, instance.ErrQuota) || errors.Is(err, instance.ErrNodeCapacity) {
			recordAdmissionDenial(c, err)
		}
		if req.Action == "preview" && len(preview.Processes) > 0 {
			response.FailWithDetailed(preview, err.Error(), c)
			return
		}
		response.FailWithMessage(err.Error(), c)
		return
	}
	if req.Action == "preview" {
		response.OkWithData(preview, c)
		return
	}
	response.Ok(c)
}
