package transfer

import (
	"context"
	"encoding/hex"
	"slices"
	"strconv"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	instanceservice "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
)

// Members can only propose a new public resource. Existing public names,
// private versions and registered sources cannot be repurposed by this flow.
func (r *Request) newPublicUpload() bool {
	return r.PublicRequest && r.Visibility == "public" && r.Source == "local" &&
		(r.Kind == "dataset" || r.Kind == "model") && r.ResourceID == "" && r.BaseVersionID == 0 &&
		!r.Extract && r.Run == "" && r.Confirmed && r.Reason != ""
}

func (j *Job) MemberPublicRequest(u *system.SysUser) bool {
	return j.newPublicUpload() && u.ID == j.OwnerID && u.ComputeAccessEnabled() &&
		u.AuthorityId == system.MedAIMemberAuthority && u.ComputeRole == "member" && u.SessionVersion > 0
}

// LibraryFiles is the final manifest. Only Files is addressable by the upload
// protocol. The server pins the inherited files before the atomic handoff.
func (j *Job) LibraryFiles() []File {
	if len(j.BaseFiles) == 0 {
		return j.Files
	}
	return slices.Concat(j.Files, j.BaseFiles)
}

func (j *Job) syncMountedFiles(ctx context.Context, scope *filemanager.Scope, version uint) error {
	if j.BaseVersionID == 0 {
		return nil
	}
	if j.Visibility != "private" || j.OwnerID == 0 || j.Source != "local" || j.Extract {
		return errDenied
	}
	return instanceservice.SyncLibraryAppend(ctx, scope, j.OwnerID, j.Kind, j.Destination, j.BaseVersionID, version, j.Files)
}

// Resolve through the authenticated owner's catalog at submission, reservation
// and finalization. No client-provided path, size or digest selects a base.
func (j *Job) prepareBase(ctx context.Context) (string, error) {
	if j.BaseVersionID == 0 || j.publicAppend() {
		return "", nil
	}
	db := global.GVA_DB.WithContext(ctx)
	id, err := strconv.ParseUint(j.ResourceID, 10, strconv.IntSize)
	if err != nil || id == 0 || j.OwnerID == 0 || j.Visibility != "private" || j.Source != "local" || j.Extract {
		return "", errDenied
	}
	var dir string
	var inherited []File
	switch j.Kind {
	case "dataset":
		var v instance.DatasetVersion
		if db.Where("dataset_id = ? AND owner_id = ? AND visibility = ?", id, j.OwnerID, "private").First(&v, j.BaseVersionID).Error != nil || v.InPlacePath != "" {
			return "", errDenied
		}
		if v.StorageMove != "" || j.Storage != "" && j.Storage != v.Storage {
			return "", TargetError("存储位置已变化或正在移动，请刷新后重试")
		}
		j.Storage = v.Storage
		dir = filemanager.DatasetVersionDirectory(v.ID)
		for _, f := range v.Manifest {
			inherited = append(inherited, File{Path: f.Path, Size: f.Size, SHA256: f.SHA256})
		}
	case "model":
		var m modellibrary.Model
		var v modellibrary.Version
		if db.Where("owner_id = ? AND visibility = ?", j.OwnerID, "private").First(&m, uint(id)).Error != nil ||
			db.Where("model_id = ?", m.ID).First(&v, j.BaseVersionID).Error != nil || v.Directory != v.TaskKey {
			return "", errDenied
		}
		if !filemanager.ValidModelDirectory(v.Directory) {
			return "", errDenied
		}
		dir = ".models/" + v.Directory
		for _, f := range v.Files {
			inherited = append(inherited, File{Path: f.Path, Size: f.Size, SHA256: f.SHA256})
		}
	default:
		return "", errDenied
	}
	if len(inherited) == 0 || len(j.Files)+len(inherited) > sourceLimit {
		return "", TargetError("追加后的文件总数须在 1 到 100000 之间")
	}
	// Check both file/file and file/parent collisions before reserving space.
	combined := Request{Files: slices.Concat(inherited, j.Files), Folder: true}
	total, err := validateFiles(&combined)
	if err != nil || total < j.Size {
		return "", TargetError("文件路径与原版本冲突或清单超限，请检查并重命名后重试")
	}
	digest := hex.EncodeToString(filemanager.ExpandedDigest(inherited))
	if j.ID != 0 && (j.BaseDigest != digest || j.BaseSize != total-j.Size || j.BaseCount != len(inherited)) {
		return "", TargetError("原版本清单已变化，请重新申请")
	}
	j.BaseFiles, j.BaseSize, j.BaseCount, j.BaseDigest = inherited, total-j.Size, len(inherited), digest
	return dir, nil
}
