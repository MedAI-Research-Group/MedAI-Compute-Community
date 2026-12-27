package instance

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) SystemDisk(c *gin.Context) {
	if utils.GetUserAuthorityId(c) != system.MedAIAdminAuthority {
		response.NoPermission(c)
		return
	}
	ctx := c.Request.Context()
	if c.Request.Method == http.MethodPut {
		var request struct {
			OwnerID *uint           `json:"ownerId"`
			Limit   json.RawMessage `json:"limitGiB"`
		}
		var limit *int64
		if c.ShouldBindJSON(&request) != nil || request.OwnerID == nil || json.Unmarshal(request.Limit, &limit) != nil {
			response.FailWithMessage("请指定账号和系统盘限额", c)
			return
		}
		c.Set("auditID", *request.OwnerID)
		c.Set("diskChange", "reset")
		if limit != nil {
			c.Set("diskChange", fmt.Sprintf("%dGiB", *limit))
		}
		if err := instance.SetSystemDiskLimit(ctx, *request.OwnerID, limit); err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
		target := "默认"
		if *request.OwnerID != 0 {
			target = fmt.Sprintf("账号 #%d", *request.OwnerID)
		}
		action := "恢复默认额度"
		if limit != nil {
			action = fmt.Sprintf("设置为 %d GiB", *limit)
		}
		c.Set("systemDiskEvent", target+"系统盘"+action)
		response.Ok(c)
		return
	}
	report, err := instance.SystemDiskReport(ctx)
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	response.OkWithData(report, c)
}

// Only fixed categories are recorded. Docker errors can include sensitive paths.
func recordDiskDenial(c *gin.Context, err error) {
	switch {
	case errors.Is(err, instance.ErrStorageQuota):
		c.Set("auditReason", "storage_quota_unavailable")
	case errors.Is(err, instance.ErrDiskQuota):
		c.Set("auditReason", "quota_exceeded")
		c.Set("systemDiskEvent", "拒绝操作："+instance.ErrDiskQuota.Error())
	case errors.Is(err, instance.ErrDiskUnavailable):
		c.Set("auditReason", "storage_quota_unavailable")
		c.Set("systemDiskEvent", "拒绝操作："+instance.ErrDiskUnavailable.Error())
	}
}
