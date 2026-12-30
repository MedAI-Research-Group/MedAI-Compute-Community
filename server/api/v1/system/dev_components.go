package system

import (
	"net/http"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/service/devcomponents"
	"github.com/gin-gonic/gin"
)

func (*SystemApi) DevComponents(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	cache := devcomponents.Default
	if c.Request.Method != http.MethodGet {
		var input struct {
			Commit string `json:"commit"`
		}
		if c.ShouldBindJSON(&input) != nil || !devcomponents.Valid(input.Commit) {
			response.FailWithMessage("请输入 VS Code 的 40 位提交 ID", c)
			return
		}
		c.Set("componentCommit", input.Commit)
		var err error
		if c.Request.Method == http.MethodPost {
			err = cache.Warm(input.Commit)
		} else {
			err = cache.Delete(input.Commit)
		}
		if err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
	}
	response.OkWithData(cache.Status(), c)
}
