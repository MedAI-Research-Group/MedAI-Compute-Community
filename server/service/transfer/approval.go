package transfer

import (
	"context"
	"encoding/hex"
	"errors"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/google/uuid"
)

// Mutations for one job must serialize across the web, SSH and background
// workers. Never hold this lock while waiting for a client to upload a chunk.
var jobLocks [257]sync.Mutex

func jobLock(id uint) *sync.Mutex { return &jobLocks[id%uint(len(jobLocks))] }

func validateFiles(r *Request) (int64, error) {
	if len(r.Files) == 0 || len(r.Files) > sourceLimit || !r.Folder && len(r.Files) != 1 {
		return 0, errInvalid
	}
	const limit int64 = 1 << 52
	var total int64
	seen := make(map[string]bool, len(r.Files))
	for i := range r.Files {
		f := &r.Files[i]
		if f.Path == "" || !sourcePathOK(f.Path) || seen[f.Path] || strings.Count(f.Path, "/") >= 128 || len(f.Path) > 4095 || f.Size < 0 || f.Size > limit-total || len(f.SHA256) != 64 {
			return 0, errInvalid
		}
		if _, err := hex.DecodeString(f.SHA256); err != nil {
			return 0, errInvalid
		}
		f.Received = 0
		f.SHA256 = strings.ToLower(f.SHA256)
		seen[f.Path] = true
		total += f.Size
	}
	for name := range seen {
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if seen[dir] {
				return 0, errInvalid
			}
		}
	}
	if r.Extract {
		name := strings.ToLower(r.Files[0].Path)
		if r.Kind != "dataset" || r.Folder || r.ExpandedSize <= 0 || r.ExpandedSize > limit-total || !(strings.HasSuffix(name, ".zip") || strings.HasSuffix(name, ".tar.gz")) {
			return 0, errInvalid
		}
	} else {
		r.ExpandedSize = 0
	}
	return total, nil
}

func validateTarget(ctx context.Context, owner uint, admin bool, r *Request) error {
	if r.Storage != "" && (r.Kind != "dataset" || (r.Storage != "ssd" && r.Storage != "hdd")) {
		return errInvalid
	}
	if r.Storage == "ssd" && !filemanager.SSDReady() {
		return TargetError("SSD 暂不可用，请选择 HDD")
	}
	if r.Visibility == "" {
		r.Visibility = "private"
	}
	if r.PublicRequest && !r.newPublicUpload() && !r.publicAppend() {
		return errDenied
	}
	if r.Visibility != "private" && !(r.Visibility == "public" && (admin || r.newPublicUpload() || r.publicAppend())) {
		return errDenied
	}
	if r.BaseVersionID != 0 && (r.ResourceID == "" || r.Source != "local" || r.Kind == "workspace" || r.Extract || r.Visibility != "private" && !r.publicAppend()) {
		return errDenied
	}
	if r.Kind == "workspace" {
		if r.DirectoryID == 0 || r.Destination == "" || !sourcePathOK(r.Destination) || r.Visibility != "private" {
			return errInvalid
		}
		r.ResourceID, r.Version = "", ""
		s, err := instance.OpenWorkDirectory(ctx, r.DirectoryID, owner, false)
		if err != nil {
			return errDenied
		}
		defer s.Close()
		if exists, err := s.TransferExists(specFor(&Record{Job: Job{Request: *r}})); err != nil || exists {
			return errConflict
		}
		return nil
	}
	if (r.Kind != "model" && r.Kind != "dataset") || r.Version == "" || len(r.Version) > 100 {
		return errInvalid
	}
	if r.ResourceID != "" {
		id, err := strconv.ParseUint(r.ResourceID, 10, 64)
		if err != nil || id == 0 || strconv.FormatUint(id, 10) != r.ResourceID {
			return errInvalid
		}
	}
	r.DirectoryID, r.Destination = 0, ""
	return nil
}

// validateTarget and Inspect check both ends as the owner, even for admins.
// Registered server sources still require review of the actual copy.
func (r *Request) selfService() bool {
	return r.Kind == "workspace" && (r.Source == "local" || r.Source == "workspace")
}

func submit(ctx context.Context, actor uint, admin bool, r Request) (Job, error) {
	var u system.SysUser
	if actor == 0 || global.GVA_DB.WithContext(ctx).First(&u, actor).Error != nil || !u.ComputeAccessEnabled() {
		return Job{}, errDenied
	}
	r.ID, r.OwnerID, r.Action, r.Label, r.Profile, r.Path = 0, 0, "", "", "", ""
	r.Name, r.Version, r.Reason = strings.TrimSpace(r.Name), strings.TrimSpace(r.Version), strings.TrimSpace(r.Reason)
	if !r.selfService() && (!r.Confirmed || r.Reason == "") {
		return Job{}, errInvalid
	}
	if r.Name == "" || len(r.Name) > 255 || len(r.Reason) > 2000 || len(r.Description) > 8000 {
		return Job{}, errInvalid
	}
	if r.PriorID != 0 {
		prior, err := Get(ctx, actor, false, r.PriorID)
		if err != nil || prior.State != "rejected" {
			return Job{}, errDenied
		}
	}
	if err := validateTarget(ctx, actor, admin, &r); err != nil {
		return Job{}, err
	}
	var size int64
	switch r.Source {
	case "ssh":
		if r.Kind != "dataset" || len(r.Files) != 0 || r.Extract || r.Folder || r.ExpandedSize != 0 {
			return Job{}, errInvalid
		}
		r.SourceID, r.SourcePath, r.Run, r.Digest, r.IndexHash = 0, "", "", "", ""
	case "local":
		r.SourceID, r.SourcePath, r.Run, r.Digest, r.IndexHash = 0, "", "", "", ""
	case "workspace", "server", "remote":
		if r.Run != "" && r.Kind != "model" {
			return Job{}, errInvalid
		}
		if r.Run == "" {
			r.Digest, r.IndexHash = "", ""
		}
		files, folder, err := Inspect(ctx, actor, r)
		if err != nil {
			return Job{}, err
		}
		if len(r.Files) > 0 {
			if len(files) != len(r.Files) || folder != r.Folder {
				return Job{}, errSource
			}
			for i, f := range files {
				if r.Files[i] != f {
					return Job{}, errSource
				}
			}
		}
		r.Files, r.Folder = files, folder
	default:
		return Job{}, errInvalid
	}
	var err error
	if r.Source != "ssh" {
		if size, err = validateFiles(&r); err != nil {
			return Job{}, err
		}
	}
	rec := Record{Key: uuid.NewString(), Job: Job{Request: r, Size: size, OwnerID: actor, Owner: u.Username, Submitted: time.Now().UTC()}}
	if r.publicAppend() {
		err = filemanager.WithDatasetMutation(func() error {
			if !rec.Job.authorized(ctx) {
				return errDenied
			}
			if admin && u.AuthorityId == system.MedAIAdminAuthority {
				rec.Job.ApprovedBy = actor
				return rec.reserve(ctx, actor)
			}
			if err := rec.Job.plan(ctx); err != nil {
				return err
			}
			rec.Job.transition(actor, "pending", "公开追加已提交，管理员批准后才可上传")
			return rec.save(ctx)
		})
		return rec.Job, err
	}
	if r.selfService() {
		err = rec.reserve(ctx, actor)
		return rec.Job, err
	}
	if r.Source == "ssh" {
		if !rec.Job.authorized(ctx) {
			return Job{}, errDenied
		}
		rec.issueSSHCode(&u)
		rec.Job.transition(actor, "preparing", "请在源服务器执行 SSH 命令，发送文件清单后进入审批")
	} else {
		rec.Job.transition(actor, "pending", "已提交申请，审批前不会传输文件")
	}
	save := func() error {
		if r.PublicRequest && !rec.Job.authorized(ctx) {
			return errDenied
		}
		if _, err := rec.Job.prepareBase(ctx); err != nil {
			return err
		}
		if a, ok := libraries[r.Kind]; ok {
			if _, err := a.plan(ctx, &rec.Job); err != nil {
				if msg, ok := err.(TargetError); ok {
					return msg
				}
				return errConflict
			}
		}
		rec.Job.BaseFiles = nil
		return rec.save(ctx)
	}
	if r.Kind == "dataset" || r.Kind == "model" {
		err = filemanager.WithDatasetMutation(save)
	} else {
		err = save()
	}
	return rec.Job, err
}

func (j *Job) admitted() bool {
	return (j.ApprovedBy != 0 || j.selfService()) && j.ExpiresAt != nil && time.Now().Before(*j.ExpiresAt)
}

func Action(ctx context.Context, actor uint, admin bool, r Request) (Job, error) {
	if actor == 0 {
		return Job{}, errDenied
	}
	if r.Action == "submit" {
		return submit(ctx, actor, admin, r)
	}
	review := r.Action == "approve" || r.Action == "reject"
	if review && !admin {
		return Job{}, errDenied
	}
	mu := jobLock(r.ID)
	mu.Lock()
	defer mu.Unlock()
	rec, err := load(ctx, actor, review, r.ID)
	if err != nil {
		return Job{}, err
	}
	j := &rec.Job
	if j.ExpiresAt != nil && !j.admitted() && j.State != "verifying" {
		return *j, rec.end(ctx, 0, "expired", "保留期限已过，请重新申请")
	}
	switch r.Action {
	case "approve", "withdraw", "reject":
		if j.State != "pending" && !(j.State == "preparing" && r.Action == "withdraw") {
			return Job{}, errState
		}
		switch r.Action {
		case "approve":
			if j.publicAppend() {
				err = filemanager.WithDatasetMutation(func() error { return rec.reserve(ctx, actor) })
			} else {
				err = rec.reserve(ctx, actor)
			}
			return *j, err
		case "withdraw":
			j.transition(actor, "withdrawn", "申请已撤回")
		case "reject":
			j.Rejection = strings.TrimSpace(r.Reason)
			if len(j.Rejection) == 0 || len(j.Rejection) > 2000 {
				return Job{}, errors.New("请填写驳回原因")
			}
			j.transition(actor, "rejected", "申请已驳回")
		}
	case "start", "retry":
		if !j.admitted() || j.State != "waiting" && j.State != "paused" && j.State != "failed" {
			return Job{}, errState
		}
		j.transition(actor, "running", "传输已开始")
	case "pause":
		if j.State != "running" {
			return Job{}, errState
		}
		j.transition(actor, "paused", "已暂停，保留已确认的进度")
	case "cancel":
		if !j.admitted() || j.State == "verifying" {
			return Job{}, errState
		}
		err = rec.end(ctx, actor, "cancelled", "传输已取消")
		return *j, err
	case "finish":
		if j.Source != "local" {
			return Job{}, errState
		}
		if j.State == "done" {
			return *j, nil
		}
		if j.State != "running" || !j.admitted() {
			return Job{}, errState
		}
		if j.BaseVersionID != 0 {
			if j.Received != j.Size {
				return Job{}, errState
			}
			// Copying and verifying a large base must outlive the browser request.
			message := "正在合并并校验新版本，关闭页面不会中断任务"
			if j.publicAppend() {
				message = "正在校验新增文件，完成后自动同步到已挂载的实例"
			}
			j.transition(actor, "verifying", message)
			if err := rec.save(ctx); err != nil {
				return Job{}, err
			}
			notifyWorker()
			return *j, nil
		}
		err = rec.finish(ctx)
		return *j, err
	default:
		return Job{}, errState
	}
	err = rec.save(ctx)
	if err == nil && j.State == "running" && !j.clientUpload() {
		notifyWorker()
	}
	return *j, err
}
