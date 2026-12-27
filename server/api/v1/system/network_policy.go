package system

import (
	"fmt"
	"net/http"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/service/networkpolicy"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (s *SystemApi) NetworkPolicy(c *gin.Context) {
	change := networkpolicy.Change{Actor: utils.GetUserID(c)}
	if c.Request.Method != http.MethodGet && c.ShouldBindJSON(&change.Target) != nil {
		response.FailWithMessage("请指定 IPv4 地址和 TCP 端口", c)
		return
	}
	c.Set("networkTarget", fmt.Sprintf("%s:%d", change.Target.IP, change.Target.Port))
	status, err := networkpolicy.Query(c.Request.Context(), c.Request.Method, change)
	if err != nil {
		if c.Request.Method != http.MethodGet {
			response.FailWithMessage(err.Error(), c)
			return
		}
		status = networkpolicy.Status{Reason: err.Error()}
	}
	response.OkWithData(status, c)
}
