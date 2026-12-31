package datasetlibrary

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"gorm.io/gorm"
)

var (
	errConflict     = errors.New("数据集名称或版本冲突，请更名或选择已有数据集的下一版本")
	errVerification = errors.New("申请、校验清单与实际数据不一致，未登记版本")
)

type Task struct {
	ID        uint   `json:"id"`
	DatasetID uint   `json:"datasetId"`
	Name      string `json:"name"`
	Number    uint   `json:"number"`
	Status    string `json:"status"`
	Reason    string `json:"reason"`
}

func (v Viewer) tasks(db *gorm.DB, visibility model.DatasetVisibility) ([]Task, uint64, error) {
	q := db.Model(&transfer.Record{}).Where("pool = ? AND remaining > 0", visibility)
	if visibility == model.DatasetPrivate {
		q = q.Where("owner_id = ?", v.ID)
	}
	var reserved int64
	if q.Select("COALESCE(SUM(remaining),0)").Scan(&reserved).Error != nil {
		return nil, 0, errUnavailable
	}
	tasks := []Task{}
	if visibility == model.DatasetPrivate || v.Admin {
		jobs, err := transfer.List(db.Statement.Context, v.ID, visibility == model.DatasetPublic)
		if err != nil {
			return nil, 0, errUnavailable
		}
		for _, j := range jobs {
			if j.Kind != "dataset" || j.Visibility != string(visibility) {
				continue
			}
			dataset, _ := utils.ParseComputeID(j.ResourceID)
			number, _ := utils.ParseComputeID(strings.TrimPrefix(j.Version, "v"))
			reason := j.Rejection
			if j.State == "failed" {
				reason = j.Message
			}
			tasks = append(tasks, Task{j.ID, dataset, j.Name, number, j.State, reason})
		}
	}
	return tasks, uint64(reserved), nil
}

// Transfers and public copies have disjoint, deterministic identifiers. No
// client input is used as a physical path, even on recovery after a restart.
func deliveryID(job uint) uint       { return job * 2 }
func publicationID(review uint) uint { return review*2 + 1 }

func target(db *gorm.DB, j *transfer.Job) (model.Dataset, uint, error) {
	var d model.Dataset
	if j == nil || j.ID > 1<<52-1 || j.Kind != "dataset" || j.OwnerID == 0 || j.Name == "" || strings.TrimSpace(j.Name) != j.Name ||
		utf8.RuneCountInString(j.Name) > 160 || strings.IndexFunc(j.Name, unicode.IsControl) >= 0 || strings.ContainsAny(j.Name, "/\\") {
		return d, 0, errVerification
	}
	n, err := utils.ParseComputeID(strings.TrimPrefix(j.Version, "v"))
	if err != nil || n == 0 || n > 1<<31-1 {
		return d, 0, transfer.TargetError("数据集平台版本须为 1 到 2147483647 的整数，来源版本和日期可填在简介中")
	}
	d.OwnerID, d.Visibility, d.Name, d.Description = j.OwnerID, model.DatasetVisibility(j.Visibility), j.Name, j.Description
	switch d.Visibility {
	case model.DatasetPrivate:
	case model.DatasetPublic:
		var user system.SysUser
		if db.First(&user, j.OwnerID).Error != nil || !user.ComputeAccessEnabled() || (user.AuthorityId != system.MedAIAdminAuthority && !j.MemberPublicRequest(&user)) {
			return d, 0, ErrAccess
		}
		d.OwnerID = 0
	default:
		return d, 0, ErrAccess
	}
	if j.ResourceID != "" {
		id, err := utils.ParseComputeID(j.ResourceID)
		if err != nil || id == 0 || strconv.FormatUint(uint64(id), 10) != j.ResourceID {
			return d, 0, ErrAccess
		}
		d.ID = id
	}
	return d, n, nil
}

func checkTarget(db *gorm.DB, d model.Dataset, n, id uint) (bool, error) {
	var existing model.Dataset
	q := db.Where("owner_id = ? AND visibility = ? AND name = ?", d.OwnerID, d.Visibility, d.Name)
	if d.ID != 0 {
		q = q.Where("id = ?", d.ID)
	}
	if q.Select("id", "last_number").Limit(1).Find(&existing).Error != nil {
		return false, errUnavailable
	}
	if d.ID != 0 && existing.ID == 0 {
		return false, ErrAccess
	}
	if existing.ID != 0 {
		var count int64
		if err := db.Model(&model.DatasetVersion{}).Where("dataset_id = ? AND in_place_path <> ''", existing.ID).Count(&count).Error; err != nil || count != 0 {
			return false, errConflict
		}
	}
	if id != 0 {
		var receipt model.DatasetVersion
		if db.Unscoped().Omit("Manifest").Limit(1).Find(&receipt, id).Error != nil {
			return false, errUnavailable
		}
		if receipt.ID != 0 {
			if receipt.DeletedAt.Valid || receipt.DatasetID != existing.ID || receipt.Number != n || receipt.OwnerID != d.OwnerID || receipt.Visibility != d.Visibility {
				return false, errConflict
			}
			return true, nil
		}
	}
	switch {
	case d.ID == 0 && existing.ID != 0:
		return false, transfer.TargetError("同名数据集已存在，请更名或在数据集详情中选择「上传新版本」")
	case d.ID == 0 && n != 1:
		return false, transfer.TargetError("新数据集的平台版本从 1 开始，来源版本和日期可填在简介中")
	case d.ID != 0 && n <= existing.LastNumber:
		return false, transfer.TargetError(fmt.Sprintf("新版本号须大于该数据集已使用的最大版本号 %d", existing.LastNumber))
	}
	return false, nil
}

func Plan(ctx context.Context, j *transfer.Job) (string, error) {
	db := global.GVA_DB.WithContext(ctx)
	d, n, err := target(db, j)
	if err != nil {
		return "", err
	}
	if j.Storage == "ssd" && (j.Size+j.ExpandedSize+j.BaseSize > filemanager.SSDLimit || d.OwnerID != 0 && j.Size+j.ExpandedSize+j.BaseSize > filemanager.SSDLimit/2) {
		return "", transfer.TargetError("超过 SSD 容量上限，请改用 HDD")
	}
	id := deliveryID(j.ID)
	if _, err = checkTarget(db, d, n, id); err != nil {
		return "", err
	}
	// Submission runs under the same mutation lock as deletion. Do not let
	// two requests reserve competing versions of one target.
	if id == 0 {
		jobs, err := activeTransfers(db, d)
		if err != nil {
			return "", err
		}
		for _, active := range jobs {
			if active.ResourceID == j.ResourceID && active.Name == j.Name {
				return "", transfer.TargetError("该数据集已有未结束的传输任务，请先在传输中心查看或处理该任务")
			}
		}
		return "", nil
	}
	return filemanager.DatasetVersionDirectory(id), nil
}

// Commit is invoked only by the transfer controller. Compare its callback to
// the authoritative approval and verify the published bytes before indexing.
func Commit(ctx context.Context, j *transfer.Job) (uint, error) {
	db := global.GVA_DB.WithContext(ctx)
	d, n, err := target(db, j)
	if err != nil {
		return 0, err
	}
	saved, err := transfer.Get(ctx, j.OwnerID, false, j.ID)
	id := deliveryID(j.ID)
	if err != nil || saved.OwnerID != j.OwnerID || saved.ApprovedBy == 0 || saved.ApprovedBy != j.ApprovedBy ||
		!saved.Confirmed || (saved.State != "verifying" && saved.State != "done") || saved.Received != saved.Size ||
		j.Received != saved.Size || j.Size != saved.Size || !reflect.DeepEqual(saved.Request, j.Request) ||
		j.Destination != filemanager.DatasetVersionDirectory(id) {
		return 0, errVerification
	}
	if done, err := checkTarget(db, d, n, id); err != nil {
		return 0, err
	} else if done {
		return id, nil
	}
	if saved.State != "verifying" || j.State != "verifying" {
		return 0, errVerification
	}
	scope, err := filemanager.OpenDatasetStorage(d.Visibility, d.OwnerID, false, j.Storage)
	if err != nil {
		return 0, errUnavailable
	}
	defer scope.Close()
	manifest, err := scope.VerifyDatasetVersion(ctx, id)
	if err != nil || !matchesDelivery(db, scope, &saved, manifest) {
		return 0, errVerification
	}
	version := newVersion(id, n, manifest)
	version.Storage = j.Storage
	err = filemanager.WithDatasetMutation(func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			if done, err := checkTarget(tx, d, n, id); err != nil || done {
				return err
			}
			return register(tx, &d, &version)
		})
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func matchesDelivery(db *gorm.DB, scope *filemanager.Scope, j *transfer.Job, files []model.DatasetFile) bool {
	if len(files) == 0 || len(j.Files) == 0 {
		return false
	}
	if j.Extract {
		if len(j.Files) != 1 || j.Files[0].Size != j.Size || j.ExpandedSize <= 0 {
			return false
		}
		var record transfer.Record
		if db.Select("key").Where("owner_id = ?", j.OwnerID).First(&record, j.ID).Error != nil {
			return false
		}
		actual := make([]transfer.File, len(files))
		for i, f := range files {
			actual[i] = transfer.File{Path: f.Path, Size: f.Size, SHA256: f.SHA256}
		}
		return scope.CheckExpandedTransfer(record.Key, actual) == nil
	}
	inputs := j.LibraryFiles()
	if len(inputs) != len(files) {
		return false
	}
	expected := make(map[string]transfer.File, len(files))
	for _, f := range inputs {
		expected[f.Path] = f
	}
	var size int64
	for _, f := range files {
		input, ok := expected[f.Path]
		if !ok || input.Size != f.Size || input.SHA256 != f.SHA256 {
			return false
		}
		size += f.Size
	}
	return size == j.Size+j.BaseSize
}

func newVersion(id, n uint, manifest []model.DatasetFile) model.DatasetVersion {
	var size int64
	for _, f := range manifest {
		size += f.Size
	}
	hash := sha256.New()
	_ = json.NewEncoder(hash).Encode(manifest)
	return model.DatasetVersion{ID: id, Number: n, Manifest: manifest, Size: size, FileCount: len(manifest), Digest: fmt.Sprintf("%x", hash.Sum(nil)), ReadyAt: time.Now().UTC()}
}

func register(tx *gorm.DB, d *model.Dataset, v *model.DatasetVersion) error {
	if d.ID == 0 {
		d.LastNumber = v.Number
		if tx.Create(d).Error != nil {
			return errConflict
		}
	} else if d.LastNumber < v.Number {
		// Public versions can be reviewed out of order. An older release
		// leaves the high-water mark untouched, even on changed-row drivers.
		r := tx.Model(&model.Dataset{}).Where("id = ? AND owner_id = ? AND visibility = ? AND last_number < ?", d.ID, d.OwnerID, d.Visibility, v.Number).
			Update("last_number", v.Number)
		if r.Error != nil || r.RowsAffected != 1 {
			return errConflict
		}
	}
	v.DatasetID, v.Visibility, v.OwnerID = d.ID, d.Visibility, d.OwnerID
	if tx.Create(v).Error != nil {
		return errConflict
	}
	return nil
}
