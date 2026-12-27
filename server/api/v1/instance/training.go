package instance

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/service/checkpoint"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) Training(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	raw, _ := c.Get("claims")
	claims, _ := raw.(*request.CustomClaims)
	if !claims.IsSelfServiceMember() || claims.BaseClaims.ID == 0 {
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
	if format := c.Query("export"); format != "" {
		var runs []string
		dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
		if c.Request.Method != http.MethodPost || c.ContentType() != "application/json" || dec.Decode(&runs) != nil || dec.Decode(new(any)) != io.EOF {
			response.FailWithMessage("导出请求无效", c)
			return
		}
		name, data, err := service.PublishTrainingExport(ctx, owner, runs, format)
		if err != nil {
			response.FailWithMessage("无法导出，请检查运行、工作目录权限和硬配额，或缩小范围", c)
			return
		}
		media := "application/json"
		if format == "csv" {
			media = "text/csv; charset=utf-8"
		}
		c.Header("Content-Disposition", "attachment; filename="+name)
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, media, data)
		return
	}
	if run := c.Query("best"); run != "" {
		var rule *checkpoint.Rule
		if c.Request.Method == http.MethodPost {
			rule = new(checkpoint.Rule)
			dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 2048))
			dec.DisallowUnknownFields()
			if c.ContentType() != "application/json" || dec.Decode(rule) != nil || dec.Decode(new(any)) != io.EOF {
				response.FailWithMessage("检查点请求无效", c)
				return
			}
		} else if c.Request.Method != http.MethodGet {
			response.NoPermission(c)
			return
		}
		result, err := service.TrainingBest(ctx, owner, run, rule)
		if err != nil {
			response.FailWithMessage("无法访问最佳模型，请核对账号、运行和工作目录", c)
			return
		}
		response.OkWithData(result, c)
		return
	}
	if c.Request.Method == http.MethodGet {
		if c.Query("series") != "" {
			page, err := service.TrainingSeries(ctx, owner, c.Query("series"), c.Query("cursor"))
			if err != nil {
				response.FailWithMessage("无法读取本次运行指标", c)
				return
			}
			response.OkWithData(page, c)
			return
		}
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
