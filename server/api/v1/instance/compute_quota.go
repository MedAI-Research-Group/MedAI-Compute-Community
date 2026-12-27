package instance

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) ComputeQuota(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx := c.Request.Context()
	admin := utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority
	if c.Request.Method == http.MethodGet {
		owner := utils.GetUserID(c)
		if owner == 0 {
			response.NoPermission(c)
			return
		}
		if admin && c.Query("mine") != "true" {
			owner = 0
		}
		report, err := instance.ComputeQuotaReport(ctx, owner)
		if err != nil {
			response.FailWithMessage("无法核对计算配额，请稍后重试", c)
			return
		}
		response.OkWithData(report, c)
		return
	}
	if !admin {
		response.NoPermission(c)
		return
	}
	var req struct {
		OwnerID *uint           `json:"ownerId"`
		Limit   json.RawMessage `json:"limit"`
	}
	if c.ShouldBindJSON(&req) != nil || req.OwnerID == nil || len(req.Limit) == 0 {
		response.FailWithMessage("请指定账号及计算配额", c)
		return
	}
	c.Set("auditID", *req.OwnerID)
	var limit *model.ComputeAmounts
	change := "reset"
	if string(req.Limit) != "null" {
		var fields map[string]*int64
		if json.Unmarshal(req.Limit, &fields) != nil || len(fields) != 5 || fields["instances"] == nil || fields["running"] == nil || fields["cpu"] == nil || fields["memoryGiB"] == nil || fields["gpu"] == nil {
			response.FailWithMessage("请完整填写五项整数配额", c)
			return
		}
		limit = &model.ComputeAmounts{Instances: *fields["instances"], Running: *fields["running"], CPU: *fields["cpu"], MemoryGiB: *fields["memoryGiB"], GPU: *fields["gpu"]}
		change = fmt.Sprintf("instances=%d,running=%d,cpu=%d,memoryGiB=%d,gpu=%d", limit.Instances, limit.Running, limit.CPU, limit.MemoryGiB, limit.GPU)
	}
	if err := instance.SetComputeQuota(ctx, *req.OwnerID, limit); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	c.Set("quotaChange", change)
	response.Ok(c)
}
