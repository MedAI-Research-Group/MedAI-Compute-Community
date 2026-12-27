package instance

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/datasetlibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func datasetViewer(c *gin.Context) datasetlibrary.Viewer {
	c.Header("Cache-Control", "private, no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
	return datasetlibrary.Viewer{ID: utils.GetUserID(c), Admin: utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority}
}

func canManageDatasets(c *gin.Context, viewer datasetlibrary.Viewer) bool {
	claims := utils.GetUserInfo(c)
	return viewer.Admin || claims != nil && claims.IsSelfServiceMember()
}

func datasetResult(c *gin.Context, result any, err error) {
	if errors.Is(err, datasetlibrary.ErrAccess) {
		response.NoPermission(c)
		return
	}
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	response.OkWithData(result, c)
}

func (*InstanceApi) DatasetLibrary(c *gin.Context) {
	viewer := datasetViewer(c)
	if len(c.QueryArray("visibility")) != 1 {
		response.FailWithMessage("请选择公开或私有数据集", c)
		return
	}
	result, err := viewer.List(c.Request.Context(), model.DatasetVisibility(c.Query("visibility")))
	datasetResult(c, result, err)
}

func (*InstanceApi) DatasetImpact(c *gin.Context) {
	viewer := datasetViewer(c)
	if !canManageDatasets(c, viewer) {
		response.NoPermission(c)
		return
	}
	id, err := utils.ParseComputeID(c.Query("datasetId"))
	version, e := utils.ParseComputeID(c.DefaultQuery("versionId", "0"))
	if err != nil || id == 0 || e != nil || len(c.QueryArray("datasetId")) != 1 || len(c.QueryArray("versionId")) > 1 {
		response.FailWithMessage("请指定数据集与待删除版本", c)
		return
	}
	result, err := viewer.Impact(c.Request.Context(), id, version)
	datasetResult(c, result, err)
}

func (*InstanceApi) DeleteDataset(c *gin.Context) {
	viewer := datasetViewer(c)
	if !canManageDatasets(c, viewer) {
		response.NoPermission(c)
		return
	}
	var input struct {
		DatasetID, VersionID uint
		Confirmation         string
	}
	if c.ShouldBindJSON(&input) != nil || input.DatasetID == 0 || input.Confirmation == "" {
		response.FailWithMessage("请先确认删除影响", c)
		return
	}
	c.Set("datasetTarget", fmt.Sprintf("dataset/%d/version/%d", input.DatasetID, input.VersionID))
	err := viewer.Delete(c.Request.Context(), input.DatasetID, input.VersionID, input.Confirmation)
	datasetResult(c, gin.H{}, err)
}

func (*InstanceApi) DatasetReview(c *gin.Context) {
	viewer := datasetViewer(c)
	if !canManageDatasets(c, viewer) {
		response.NoPermission(c)
		return
	}
	if c.Request.Method == http.MethodPost {
		var input datasetlibrary.Application
		if c.ShouldBindJSON(&input) != nil || input.VersionID == 0 {
			response.FailWithMessage("请核对公开申请", c)
			return
		}
		c.Set("datasetTarget", fmt.Sprintf("dataset/version/%d", input.VersionID))
		c.Set("auditOwnerID", viewer.ID)
		review, err := viewer.Apply(c.Request.Context(), input)
		datasetResult(c, review, err)
		return
	}
	if !viewer.Admin {
		response.NoPermission(c)
		return
	}
	var input struct {
		ID             uint
		Action, Reason string
		Background     bool
	}
	if c.ShouldBindJSON(&input) != nil || input.ID == 0 {
		response.FailWithMessage("请核对审核操作", c)
		return
	}
	c.Set("datasetTarget", fmt.Sprintf("dataset/review/%d", input.ID))
	switch input.Action {
	case "approve", "reject", "cancel", "retry":
		c.Set("datasetDecision", input.Action)
	}
	var review model.DatasetReview
	var err error
	if input.Background && (input.Action == "approve" || input.Action == "retry") {
		review, err = viewer.QueuePublication(c.Request.Context(), input.ID, input.Action)
	} else {
		review, err = viewer.Decide(c.Request.Context(), input.ID, input.Action, input.Reason)
	}
	if review.VersionID != 0 {
		c.Set("auditOwnerID", review.OwnerID)
		c.Set("datasetTarget", fmt.Sprintf("dataset/review/%d/version/%d", review.ID, review.VersionID))
	}
	datasetResult(c, review, err)
}
