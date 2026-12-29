package instance

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) Training(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	raw, _ := c.Get("claims")
	claims, _ := raw.(*request.CustomClaims)
	if !claims.CanUsePersonalTools() {
		response.NoPermission(c)
		return
	}
	ctx, owner := c.Request.Context(), claims.BaseClaims.ID
	if run := c.Query("artifact"); run != "" {
		if c.Request.Method != http.MethodGet {
			response.NoPermission(c)
			return
		}
		file, size, err := service.TrainingArtifact(ctx, owner, run, c.Query("sha256"))
		if err != nil {
			response.FailWithMessage("模型已清理、发生变化或无权访问，请重新复核", c)
			return
		}
		defer file.Close()
		c.Header("Content-Disposition", "attachment; filename=best-"+run+".safetensors")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Length", strconv.FormatInt(size, 10))
		c.Header("Content-Type", "application/octet-stream")
		if _, err := io.Copy(c.Writer, file); err != nil {
			// Content-Length makes an interrupted stream fail in the client.
			c.Set("operationFailed", true)
			c.Abort()
		}
		return
	}
	if c.Query("export") != "" || c.Query("best") != "" || c.Query("series") != "" {
		response.FailWithMessage("不支持的训练请求", c)
		return
	}
	if c.Request.Method == http.MethodGet {
		if c.Query("result") != "" {
			id, err := strconv.ParseUint(c.Query("result"), 10, 32)
			if err == nil {
				if result, err := service.TrainingResult(ctx, owner, uint(id)); err == nil {
					response.OkWithData(result, c)
					return
				}
			}
			response.FailWithMessage("无法读取训练结果，请核对账号与实例", c)
			return
		}
		if c.Query("archive") == "1" {
			before, err := utils.ParseComputeID(c.DefaultQuery("before", "0"))
			if err == nil {
				rows, err := service.ExperimentArchive(ctx, owner, before)
				if err == nil {
					response.OkWithData(rows, c)
					return
				}
			}
			response.FailWithMessage("无法读取实验档案", c)
			return
		}
		id, err := strconv.ParseUint(c.Query("ID"), 10, 32)
		if err == nil && id > 0 {
			if c.Query("preview") == "1" {
				preview, err := service.PreviewTraining(ctx, owner, uint(id))
				if err != nil {
					response.FailWithMessage("无法核实训练环境", c)
					return
				}
				response.OkWithData(preview, c)
				return
			}
			data, err := service.TrainingHistory(ctx, owner, uint(id), c.Query("run"))
			if err == nil {
				response.OkWithData(data, c)
				return
			}
		}
		response.FailWithMessage("无法读取训练记录或日志，请核对实例与工作目录", c)
		return
	}
	var change service.TrainingChange
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
	dec.DisallowUnknownFields()
	if c.Request.Method != http.MethodPost || c.ContentType() != "application/json" || dec.Decode(&change) != nil || dec.Decode(new(any)) != io.EOF || change.ID == 0 {
		response.FailWithMessage("训练请求无效", c)
		return
	}
	c.Set("auditID", change.ID)
	if change.Op != "submit" && change.Op != "plan" && change.Op != "cancel" {
		response.FailWithMessage("训练请求无效", c)
		return
	}
	if change.Op == "submit" {
		run, err := service.SubmitTraining(ctx, owner, change)
		if err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
		response.OkWithData(run, c)
		return
	}
	if service.ChangeTraining(ctx, owner, change) != nil {
		response.FailWithMessage("无法修改训练，请刷新并核对实例、批次和工作目录", c)
		return
	}
	response.Ok(c)
}
