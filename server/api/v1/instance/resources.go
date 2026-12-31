package instance

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/service/resourceadmin"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func resourceResult(c *gin.Context, data any, err error) {
	switch {
	case errors.Is(err, resourceadmin.ErrDenied):
		response.NoPermission(c)
	case err != nil:
		response.FailWithMessage(resourceadmin.Reason(err), c)
	default:
		response.OkWithData(data, c)
	}
}

func (*InstanceApi) ResourceOwners(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if !modelAdmin(c) {
		response.NoPermission(c)
		return
	}
	rows, err := resourceadmin.Owners(c.Request.Context())
	resourceResult(c, rows, err)
}

func (*InstanceApi) ResourceMoves(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if !modelAdmin(c) {
		response.NoPermission(c)
		return
	}
	rows, err := resourceadmin.List(c.Request.Context())
	resourceResult(c, rows, err)
}

func (*InstanceApi) DatasetDuplicates(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if !modelAdmin(c) {
		response.NoPermission(c)
		return
	}
	ctx, actor := c.Request.Context(), utils.GetUserInfo(c).BaseClaims.ID
	if c.Request.Method == http.MethodGet {
		status, err := resourceadmin.Duplicates(ctx, actor)
		resourceResult(c, status, err)
		return
	}
	var in struct{ Action, ID, Confirmation string }
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if c.ShouldBindJSON(&in) != nil || (in.Action != "scan" && in.Action != "clean") {
		c.Set("operationFailed", true)
		response.FailWithMessage("请核对检测操作", c)
		return
	}
	c.Set("datasetDecision", in.Action)
	err := resourceadmin.QueueDuplicates(ctx, actor, in.Action, in.ID, in.Confirmation)
	if err != nil {
		c.Set("operationFailed", true)
	}
	resourceResult(c, gin.H{}, err)
}

func (*InstanceApi) ResourceApprovals(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if !modelAdmin(c) {
		response.NoPermission(c)
		return
	}
	rows, err := resourceadmin.Approvals(c.Request.Context())
	resourceResult(c, rows, err)
}

func (*InstanceApi) UpdateDataset(c *gin.Context) { updateResource(c, "dataset") }
func (*InstanceApi) UpdateModel(c *gin.Context)   { updateResource(c, "model") }

func updateResource(c *gin.Context, kind string) {
	c.Header("Cache-Control", "private, no-store")
	claims := utils.GetUserInfo(c)
	if !claims.CanUsePersonalTools() {
		response.NoPermission(c)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	var in resourceadmin.Change
	if c.ShouldBindJSON(&in) != nil || in.ID == 0 {
		response.FailWithMessage("请核对资源信息", c)
		return
	}
	c.Set(kind+"Target", fmt.Sprintf("%s/%d", kind, in.ID))
	c.Set("auditID", in.ID)
	if kind == "dataset" && in.Action == "storage" {
		if !modelAdmin(c) {
			response.NoPermission(c)
			return
		}
		c.Set("datasetDecision", "storage")
		err := resourceadmin.QueueStorage(c.Request.Context(), claims.BaseClaims.ID, in.ID, in.VersionID, in.Storage)
		resourceResult(c, gin.H{}, err)
		return
	}
	if in.Action == "private" {
		c.Set(kind+"Decision", "private")
		c.Set("auditOwnerID", in.OwnerID)
	} else if in.Visibility == "private" {
		c.Set("auditOwnerID", claims.BaseClaims.ID)
	}
	job, err := resourceadmin.Update(c.Request.Context(), claims.BaseClaims.ID, modelAdmin(c), kind, in)
	resourceResult(c, gin.H{"moveId": job.ID}, err)
}
