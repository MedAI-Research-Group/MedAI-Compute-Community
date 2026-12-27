package instance

import (
	"encoding/json"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"net/http"
	"strconv"
)

func (*InstanceApi) StorageQuota(c *gin.Context) {
	admin := utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority
	ctx := c.Request.Context()
	c.Header("Cache-Control", "private, no-store")
	if c.Request.Method == http.MethodPut {
		if !admin {
			response.NoPermission(c)
			return
		}
		var input struct {
			OwnerID  *uint
			Kind     string
			LimitGiB json.RawMessage
		}
		var limit *int64
		if c.ShouldBindJSON(&input) != nil || input.OwnerID == nil || json.Unmarshal(input.LimitGiB, &limit) != nil {
			response.FailWithMessage("请指定存储类型、账号及限额", c)
			return
		}
		c.Set("auditID", *input.OwnerID)
		switch input.Kind {
		case "workspace", "private", "public":
			c.Set("storageKind", input.Kind)
		}
		if limit == nil {
			c.Set("storageChange", "default")
		} else if *limit > 0 {
			c.Set("storageChange", strconv.FormatInt(*limit, 10)+"GiB")
		}
		if err := instance.SetStorageLimit(ctx, input.Kind, *input.OwnerID, limit); err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
		response.Ok(c)
		return
	}
	report, err := instance.StorageQuotaReport(ctx, utils.GetUserID(c), admin)
	if err != nil {
		response.FailWithMessage("无法核实存储用量", c)
		return
	}
	response.OkWithData(report, c)
}
