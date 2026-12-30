// Package modeldelivery connects transfer approvals to the immutable model catalog.
package modeldelivery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strconv"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	lib "github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"gorm.io/gorm"
)

func WithPublicSpace(ctx context.Context, size int64, publish func(context.Context, string, lib.UploadCheck) error) error {
	return transfer.WithPublicSpace(ctx, size, func(ctx context.Context) error {
		scope, err := instance.TransferTarget(ctx, "public", 0, 0)
		if err != nil {
			return lib.ErrStorage
		}
		defer scope.Close()
		return publish(ctx, scope.LibraryRoot(), Uploading)
	})
}

func delivery(ctx context.Context, j *transfer.Job) (lib.Delivery, error) {
	var d lib.Delivery
	if j == nil || j.Kind != "model" || j.OwnerID == 0 || !j.Confirmed || j.Extract {
		return d, lib.ErrDenied
	}
	var account system.SysUser
	if global.GVA_DB.WithContext(ctx).First(&account, j.OwnerID).Error != nil || !account.ComputeAccessEnabled() {
		return d, lib.ErrDenied
	}
	d = lib.Delivery{
		TaskID: j.ID, OwnerID: j.OwnerID, Name: j.Name, Version: j.Version, Description: j.Description, Source: j.Source,
		Destination: j.Destination, Visibility: j.Visibility, Size: j.Size + j.BaseSize, ApprovedBy: j.ApprovedBy, Admin: account.AuthorityId == system.MedAIAdminAuthority,
		PublicRequest: j.MemberPublicRequest(&account),
	}
	if j.ResourceID != "" {
		id, err := strconv.ParseUint(j.ResourceID, 10, strconv.IntSize)
		if err != nil || id == 0 || strconv.FormatUint(id, 10) != j.ResourceID {
			return d, lib.ErrDenied
		}
		d.ModelID = uint(id)
	}
	d.Files = manifest(j)
	return d, nil
}

func bindTraining(ctx context.Context, j *transfer.Job, d *lib.Delivery) error {
	if j.Run == "" {
		return nil
	}
	index, hash, err := instance.TransferArtifactIndex(ctx, j.OwnerID, j.SourceID, j.Run, j.Digest)
	if err != nil || hash != j.IndexHash || len(j.Files) != 1 || j.Files[0].Path != index.Path {
		return errors.New("历史模型索引已变化，请重新选择")
	}
	d.Training = &index
	return nil
}

func manifest(j *transfer.Job) []lib.File {
	inputs := j.LibraryFiles()
	files := make([]lib.File, 0, len(inputs))
	for _, f := range inputs {
		files = append(files, lib.File{Path: f.Path, Size: f.Size, SHA256: f.SHA256})
	}
	return files
}

func Verify(ctx context.Context, j *transfer.Job, root *os.Root) error {
	return lib.VerifyIndices(ctx, root, manifest(j))
}

func Plan(ctx context.Context, j *transfer.Job) (string, error) {
	d, err := delivery(ctx, j)
	if err != nil {
		return "", err
	}
	if err = bindTraining(ctx, j, &d); err != nil {
		return "", err
	}
	j.Training = d.Training
	db := global.GVA_DB.WithContext(ctx)
	target, err := lib.Plan(db, d)
	if err != nil || j.ID != 0 {
		return target, err
	}
	// Submission holds the same mutation lock as removal. Reserve a new
	// model's name, or just the version number for an existing model.
	busy, err := activeTransfers(db, func(other transfer.Job) bool {
		if other.Visibility != j.Visibility || (j.Visibility == "private" && other.OwnerID != j.OwnerID) || other.ResourceID != j.ResourceID {
			return false
		}
		if j.ResourceID == "" {
			return other.Name == j.Name
		}
		return other.Version == j.Version
	})
	if err != nil {
		return "", err
	}
	if busy {
		return "", lib.ErrConflict
	}
	return target, nil
}

// Commit is invoked after atomic file publication. A callback never supplies
// authority by itself, including when it is replayed after a lost response.
func Commit(ctx context.Context, j *transfer.Job) (uint, error) {
	if j == nil || j.ID == 0 || j.ApprovedBy == 0 || j.Received != j.Size || (j.State != "verifying" && j.State != "done") {
		return 0, lib.ErrDenied
	}
	saved, err := transfer.Get(ctx, j.OwnerID, false, j.ID)
	if err != nil || saved.OwnerID != j.OwnerID || saved.ApprovedBy != j.ApprovedBy || saved.Size != j.Size || saved.Received != j.Size ||
		saved.State != "verifying" && saved.State != "done" || !reflect.DeepEqual(saved.Request, j.Request) {
		return 0, lib.ErrDenied
	}
	for _, f := range saved.Files {
		if f.Received != f.Size {
			return 0, lib.ErrContent
		}
	}
	d, err := delivery(ctx, &saved)
	if err != nil {
		return 0, err
	}
	// Once registered, a receipt belongs to the immutable copy. A later
	// checkpoint change or removal of its source must not invalidate it.
	db := global.GVA_DB.WithContext(ctx)
	if id, err := lib.Receipt(db, d); id != 0 || err != nil || saved.State == "done" || j.State == "done" {
		return id, err
	}
	// The transfer controller persists this server-side selection just
	// before publishing. A restart must not bind the delivered bytes to a
	// new experiment index, even when its weight digest is identical.
	if index := saved.Training; index != nil {
		if saved.Run == "" || index.Run != saved.Run || index.SHA256 != saved.Digest || index.Size != saved.Size ||
			len(saved.Files) != 1 || index.Path != saved.Files[0].Path || index.SHA256 != saved.Files[0].SHA256 {
			return 0, lib.ErrContent
		}
		d.Training = index
	} else if err := bindTraining(ctx, &saved, &d); err != nil {
		return 0, err
	}
	owner := d.OwnerID
	if d.Visibility == "public" {
		owner = 0
	}
	collection, err := lib.Collection(d.Visibility, owner)
	if err != nil {
		return 0, err
	}
	d.Verified = true
	return lib.Register(ctx, db, d, collection)
}

func Uploading(db *gorm.DB, modelID uint, taskKeys map[string]bool) (bool, error) {
	id := fmt.Sprint(modelID)
	return activeTransfers(db, func(j transfer.Job) bool {
		return modelID != 0 && j.ResourceID == id || taskKeys[fmt.Sprintf("task-%d", j.ID)] ||
			j.BaseVersionID != 0 && taskKeys[fmt.Sprintf("version-%d", j.BaseVersionID)]
	})
}

func activeTransfers(db *gorm.DB, matches func(transfer.Job) bool) (bool, error) {
	var rows []transfer.Record
	if err := db.Select("id", "job").Where("state IN ?", []string{"pending", "waiting", "running", "paused", "verifying", "failed"}).Find(&rows).Error; err != nil {
		return false, err
	}
	for _, row := range rows {
		j := row.Job
		j.ID = row.ID
		if j.Kind == "model" && (j.State != "failed" || j.ExpiresAt != nil) && matches(j) {
			return true, nil
		}
	}
	return false, nil
}
