package instance

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/jumpbox"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) Transfers(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	claims := utils.GetUserInfo(c)
	if claims == nil || claims.BaseClaims.ID == 0 || claims.AuthorityId != system.MedAIAdminAuthority && !claims.IsSelfServiceMember() {
		response.NoPermission(c)
		return
	}
	actor, admin := claims.BaseClaims.ID, claims.AuthorityId == system.MedAIAdminAuthority
	var data any
	var err error
	switch c.Request.Method {
	case http.MethodGet:
		data, err = transferList(c, actor, admin)
	case http.MethodPost:
		data, err = transferAction(c, actor, admin)
	case http.MethodPut:
		data, err = transferChunk(c, actor)
	default:
		response.NoPermission(c)
		return
	}
	if err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	response.OkWithData(data, c)
}

// A reviewer may see application metadata, not the applicant's private tree.
func transferView(j transfer.Job, actor uint, detail bool) transfer.Job {
	j.BaseFiles, j.BaseDigest = nil, ""
	if !detail {
		j.Events = nil
	}
	if actor != j.OwnerID {
		j.SourcePath, j.Destination, j.Result, j.Run, j.Digest = "", "", "", "", ""
	}
	if !detail || actor != j.OwnerID {
		j.Files = nil
		j.Training = nil
		j.IndexHash = ""
	}
	return j
}

type transferDetail struct {
	transfer.Job
	FileCount      int    `json:"fileCount"`
	ManifestRef    string `json:"manifestRef"`
	SourceRef      string `json:"sourceRef"`
	DestinationRef string `json:"destinationRef"`
}

// References let a reviewer compare a resubmission without receiving raw
// paths or file hashes. Progress and internal publication paths are mutable.
func reviewDetail(j transfer.Job, actor uint) transferDetail {
	ref := func(parts ...any) string {
		b, _ := json.Marshal(parts)
		return fmt.Sprintf("%x", sha256.Sum256(b))[:16]
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	if j.BaseVersionID != 0 {
		_ = enc.Encode(j.BaseDigest)
	}
	for _, f := range j.Files {
		f.Received = 0
		_ = enc.Encode(f)
	}
	destination := j.Destination
	if j.Kind != "workspace" {
		destination = j.Name
	}
	return transferDetail{
		Job:            transferView(j, actor, true),
		FileCount:      len(j.Files),
		ManifestRef:    fmt.Sprintf("%x", h.Sum(nil)[:8]),
		SourceRef:      ref(j.OwnerID, j.Source, j.SourceID, j.SourcePath, j.Run, j.IndexHash),
		DestinationRef: ref(j.OwnerID, j.Kind, j.Visibility, j.DirectoryID, j.ResourceID, j.Version, destination),
	}
}

func transferList(c *gin.Context, actor uint, admin bool) (any, error) {
	ctx := c.Request.Context()
	if raw, ok := c.GetQuery("id"); ok {
		id, err := utils.ParseComputeID(raw)
		if err != nil || id == 0 {
			return nil, errors.New("任务编号无效")
		}
		c.Set("auditID", id)
		j, err := transfer.Get(ctx, actor, admin, id)
		return reviewDetail(j, actor), err
	}
	jobs, err := transfer.List(ctx, actor, admin)
	if err != nil {
		return nil, err
	}
	for i, j := range jobs {
		jobs[i] = transferView(j, actor, false)
	}
	publications, err := transferPublications(global.GVA_DB.WithContext(ctx), actor, admin)
	if err != nil {
		return nil, errors.New("暂时无法读取公开发布记录，请刷新重试")
	}
	sources, err := transfer.Grants(ctx, actor, admin)
	if err != nil {
		return nil, err
	}
	var dirs []struct {
		ID   uint   `json:"id"`
		Name string `json:"name"`
	}
	if global.GVA_DB.WithContext(ctx).Model(&model.WorkDirectory{}).Select("id", "name").Where("owner_id = ?", actor).Order("id").Find(&dirs).Error != nil {
		return nil, errors.New("工作目录不可用")
	}
	space, reasons := transfer.Space(ctx, actor)
	return gin.H{"jobs": jobs, "publications": publications, "sources": sources, "directories": dirs, "space": space, "spaceReasons": reasons, "chunkSize": transfer.ChunkSize, "ssh": jumpbox.Status()}, nil
}

func transferAction(c *gin.Context, actor uint, admin bool) (any, error) {
	ctx := c.Request.Context()
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<20)
	var r transfer.Request
	if c.ShouldBindJSON(&r) != nil {
		return nil, errors.New("请检查申请信息和文件清单")
	}
	switch r.Action {
	case "submit", "approve", "reject", "withdraw", "start", "pause", "retry", "cancel", "finish", "inspect", "browse", "grant", "revoke", "sshCode":
		c.Set("transferAction", r.Action)
		c.Set("auditID", r.ID)
	default:
		return nil, errors.New("不支持的传输操作")
	}
	if (r.Action == "submit" && r.Source == "ssh" || r.Action == "sshCode") && !jumpbox.Status().Running {
		return nil, errors.New("SSH 服务暂不可用，请联系管理员")
	}
	switch r.Action {
	case "sshCode":
		code, err := transfer.ResetSSHCode(ctx, actor, r.ID)
		if err != nil {
			return nil, err
		}
		c.Set("auditOwnerID", actor)
		return gin.H{"sshCode": code}, nil
	case "inspect":
		files, folder, err := transfer.Inspect(ctx, actor, r)
		if err != nil {
			return nil, err
		}
		result := gin.H{"files": files, "folder": folder}
		if r.Run != "" {
			index, hash, err := instance.TransferArtifactIndex(ctx, actor, r.SourceID, r.Run, r.Digest)
			if err != nil || hash != r.IndexHash || len(files) != 1 || index.Path != files[0].Path || index.SHA256 != files[0].SHA256 {
				return nil, errors.New("历史模型索引已变化，请重新选择")
			}
			result["training"] = index
		}
		return result, nil
	case "browse":
		entries, err := transfer.Browse(ctx, actor, r)
		return gin.H{"entries": entries}, err
	case "grant", "revoke":
		if !admin {
			return nil, errors.New("仅管理员可管理来源")
		}
		if r.Action == "revoke" {
			return gin.H{}, transfer.RevokeSource(ctx, r.ID)
		}
		grant, err := transfer.GrantSource(ctx, r)
		c.Set("auditID", grant.ID)
		return grant, err
	}
	j, err := transfer.Action(ctx, actor, admin, r)
	if err == nil {
		c.Set("auditID", j.ID)
		c.Set("auditOwnerID", j.OwnerID)
		if j.SSHCode != "" && j.OwnerID == actor {
			return struct {
				transfer.Job
				Code string `json:"sshCode"`
			}{transferView(j, actor, true), j.SSHCode}, nil
		}
	}
	return transferView(j, actor, true), err
}

func transferChunk(c *gin.Context, actor uint) (any, error) {
	ctx := c.Request.Context()
	id, e1 := utils.ParseComputeID(c.Query("id"))
	index, e2 := strconv.Atoi(c.Query("file"))
	offset, e3 := strconv.ParseInt(c.Query("offset"), 10, 64)
	bad := errors.New("分片参数无效或超出限制")
	if e1 != nil || e2 != nil || e3 != nil || id == 0 || offset < 0 || index < 0 || c.Request.ContentLength > transfer.ChunkSize || c.ContentType() != "application/octet-stream" {
		return nil, bad
	}
	c.Set("auditID", id)
	c.Set("transferAction", "chunk")
	j, err := transfer.Get(ctx, actor, false, id)
	if err != nil || !j.AcceptsChunk(true, index, offset) {
		return nil, errors.New("请确认任务已开始，且文件和分片位置与任务一致")
	}
	b, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, transfer.ChunkSize))
	if err != nil {
		return nil, bad
	}
	n, err := transfer.Chunk(ctx, actor, id, index, offset, b)
	return gin.H{"received": n}, err
}
