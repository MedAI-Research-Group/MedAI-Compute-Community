package instance

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modeldelivery"
	lib "github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func modelDB(c *gin.Context) *gorm.DB {
	c.Header("Cache-Control", "private, no-store")
	return global.GVA_DB.WithContext(c.Request.Context())
}

func modelAdmin(c *gin.Context) bool {
	return utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority
}

func modelInput(c *gin.Context, dst any) bool {
	if !modelAdmin(c) && !utils.GetUserInfo(c).IsSelfServiceMember() {
		response.NoPermission(c)
		return false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
	if c.ShouldBindJSON(dst) != nil {
		response.FailWithMessage("请核对模型操作参数", c)
		return false
	}
	return true
}

func modelResult(c *gin.Context, data any, err error) {
	var message lib.Message
	switch {
	case errors.Is(err, lib.ErrDenied):
		response.NoPermission(c)
	case err == nil:
		response.OkWithData(data, c)
	case errors.As(err, &message):
		response.FailWithMessage(message.Error(), c)
	default:
		response.FailWithMessage("模型库操作失败，请稍后重试", c)
	}
}

func (*InstanceApi) Models(c *gin.Context) {
	rows, err := lib.List(modelDB(c), utils.GetUserID(c), modelAdmin(c))
	if err != nil {
		response.FailWithMessage("模型库暂不可用", c)
		return
	}
	response.OkWithData(rows, c)
}

func (*InstanceApi) ModelQuota(c *gin.Context) {
	db := modelDB(c)
	out := gin.H{}
	for _, scope := range []model.DatasetVisibility{model.DatasetPrivate, model.DatasetPublic} {
		owner := utils.GetUserID(c)
		q := db.Model(&transfer.Record{}).Where("pool = ? AND remaining > 0", string(scope))
		if scope == model.DatasetPrivate {
			q = q.Where("owner_id = ?", owner)
		} else {
			owner = 0
		}
		var reserved int64
		u, err := instance.LibraryUsage(c.Request.Context(), scope, owner)
		if err != nil || q.Select("COALESCE(SUM(remaining),0)").Scan(&reserved).Error != nil {
			response.FailWithMessage("无法读取模型库配额", c)
			return
		}
		out[string(scope)] = gin.H{
			"modelUsed": u.ModelUsed, "datasetUsed": u.DatasetUsed,
			"used": u.UsedBytes, "limit": u.LimitGiB << 30, "reserved": reserved,
			"enforced": u.Enforced, "reason": u.Reason,
		}
	}
	response.OkWithData(out, c)
}

func (*InstanceApi) DeleteModel(c *gin.Context) {
	var in struct {
		ModelID, VersionID uint
		VersionIDs         []uint
		Confirm            bool
	}
	if !modelInput(c, &in) {
		return
	}
	c.Set("auditID", in.ModelID)
	c.Set("modelTarget", fmt.Sprintf("model/%d/version/%d", in.ModelID, in.VersionID))
	db := modelDB(c)
	var m lib.Model
	if in.ModelID != 0 && db.Select("owner_id").First(&m, in.ModelID).Error == nil {
		c.Set("auditOwnerID", m.OwnerID)
	}
	if in.ModelID == 0 || !in.Confirm {
		response.FailWithMessage("请先确认删除范围", c)
		return
	}
	err := lib.Remove(db, utils.GetUserID(c), modelAdmin(c), in.ModelID, in.VersionID, modeldelivery.Uploading, in.VersionIDs...)
	modelResult(c, gin.H{}, err)
}

func (*InstanceApi) ApplyForPublication(c *gin.Context) {
	var in lib.Application
	if !modelInput(c, &in) {
		return
	}
	c.Set("auditID", in.VersionID)
	db := modelDB(c)
	r, err := lib.Apply(db, utils.GetUserID(c), in)
	if err == nil {
		setReviewTarget(c, r)
	} else {
		// A denied application may refer to another member's version.
		c.Set("modelTarget", fmt.Sprintf("model/version/%d", in.VersionID))
		var m lib.Model
		version := db.Model(&lib.Version{}).Select("model_id").Where("id = ?", in.VersionID)
		if in.VersionID != 0 && db.Select("id", "owner_id").Where("id = (?)", version).First(&m).Error == nil {
			c.Set("auditOwnerID", m.OwnerID)
			c.Set("modelTarget", fmt.Sprintf("model/%d/version/%d", m.ID, in.VersionID))
		}
	}
	modelResult(c, r, err)
}

func (*InstanceApi) ModelReviews(c *gin.Context) {
	if !modelAdmin(c) {
		response.NoPermission(c)
		return
	}
	rows, err := lib.Reviews(modelDB(c))
	if err != nil {
		response.FailWithMessage("暂时无法读取公开申请", c)
		return
	}
	response.OkWithData(rows, c)
}

func setReviewTarget(c *gin.Context, review lib.Review) {
	c.Set("auditOwnerID", review.OwnerID)
	c.Set("modelTarget", fmt.Sprintf("model/%d/version/%d/review/%d", review.ModelID, review.VersionID, review.ID))
}

func reviewAudit(c *gin.Context, db *gorm.DB, id uint) {
	c.Set("auditID", id)
	var review lib.Review
	if id != 0 && db.Select("id", "version_id", "owner_id", "model_id").First(&review, id).Error == nil {
		setReviewTarget(c, review)
	}
}

func (*InstanceApi) ModelReviewFile(c *gin.Context) {
	if !modelAdmin(c) {
		response.NoPermission(c)
		return
	}
	id, err := utils.ParseComputeID(c.Query("id"))
	if err != nil || len(c.QueryArray("id")) != 1 || len(c.QueryArray("path")) != 1 {
		response.FailWithMessage("请指定核验文件", c)
		return
	}
	name := c.Query("path")
	db := modelDB(c)
	reviewAudit(c, db, id)
	f, size, err := lib.ReviewFile(db, id, name)
	if err != nil {
		modelResult(c, nil, err)
		return
	}
	defer f.Close()
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)}))
	c.Header("X-Content-Type-Options", "nosniff")
	c.DataFromReader(http.StatusOK, size, "application/octet-stream", f, nil)
}

func withModelSpace(ctx context.Context, size int64, publish func(context.Context, string) error) error {
	return transfer.WithPublicSpace(ctx, size, func(ctx context.Context) error {
		scope, err := instance.TransferTarget(ctx, "public", 0, 0)
		if err != nil {
			return err
		}
		defer scope.Close()
		return publish(ctx, scope.LibraryRoot())
	})
}

func (*InstanceApi) DecideModelReview(c *gin.Context) {
	if !modelAdmin(c) {
		response.NoPermission(c)
		return
	}
	var in struct {
		ID             uint
		Action, Reason string
	}
	if !modelInput(c, &in) {
		return
	}
	db := modelDB(c)
	reviewAudit(c, db, in.ID)
	if !lib.ValidDecision(in.Action) {
		response.FailWithMessage("未知的审核操作", c)
		return
	}
	c.Set("modelDecision", in.Action)
	err := lib.Decide(c.Request.Context(), db, utils.GetUserID(c), in.ID, in.Action, in.Reason, withModelSpace)
	modelResult(c, gin.H{}, err)
}
