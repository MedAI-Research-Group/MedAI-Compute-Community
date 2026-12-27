package instance

import (
	"encoding/json"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
)

func (*InstanceApi) Jupyter(c *gin.Context) { serveTool(c, false) }

func (*InstanceApi) TensorBoard(c *gin.Context) { serveTool(c, true) }

func serveTool(c *gin.Context, board bool) {
	c.Header("Cache-Control", "no-store")
	raw, _ := c.Get("claims")
	claims, _ := raw.(*request.CustomClaims)
	if !claims.IsSelfServiceMember() {
		response.NoPermission(c)
		return
	}
	var input struct {
		ID                 uint
		Directory, Op, Run string
	}
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	dec.DisallowUnknownFields()
	if c.ContentType() != "application/json" || dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || input.ID == 0 || board != (input.Run != "") {
		response.FailWithMessage("请求无效", c)
		return
	}
	c.Set("auditID", input.ID)
	link, err := service.OpenTool(c.Request.Context(), utils.GetToken(c), claims.BaseClaims.ID, input.ID, input.Directory, input.Op, input.Run)
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	response.OkWithData(link, c)
}
