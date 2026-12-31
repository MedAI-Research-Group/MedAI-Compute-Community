package datasetlibrary

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/audit"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"gorm.io/gorm"
)

var (
	openReviews    = []string{"pending", "publishing", "failed"}
	reviewLocks    [127]sync.Mutex
	errReviewState = errors.New("申请状态已变化，请刷新后重试")
)

type Application struct {
	VersionID                              uint
	Source, License, Purpose, Restrictions string
}

func (v Viewer) Apply(ctx context.Context, a Application) (model.DatasetReview, error) {
	var review model.DatasetReview
	for _, field := range []*string{&a.Source, &a.License, &a.Purpose, &a.Restrictions} {
		*field = strings.TrimSpace(*field)
		if *field == "" || len(*field) > 6000 {
			return review, errors.New("请填写来源、授权、用途和限制")
		}
	}
	if v.ID == 0 || a.VersionID == 0 {
		return review, ErrAccess
	}
	err := filemanager.WithDatasetMutation(func() error {
		db := global.GVA_DB.WithContext(ctx)
		var version model.DatasetVersion
		var d model.Dataset
		if db.Omit("Manifest").Where("visibility = ? AND owner_id = ?", model.DatasetPrivate, v.ID).First(&version, a.VersionID).Error != nil ||
			version.StorageMove != "" || db.Where("visibility = ? AND owner_id = ?", model.DatasetPrivate, v.ID).First(&d, version.DatasetID).Error != nil {
			return ErrAccess
		}
		var count int64
		if db.Model(&review).Where("version_id = ? AND status IN ?", a.VersionID, []string{"pending", "publishing", "failed", "approved"}).Count(&count).Error != nil {
			return errUnavailable
		}
		if count != 0 {
			return errors.New("该版本已申请公开或已经发布")
		}
		review = model.DatasetReview{OwnerID: v.ID, DatasetID: d.ID, VersionID: a.VersionID, Name: d.Name, Number: version.Number,
			Source: a.Source, License: a.License, Purpose: a.Purpose, Restrictions: a.Restrictions, Status: "pending", MoveOnPublish: true}
		if db.Create(&review).Error != nil {
			return errUnavailable
		}
		return nil
	})
	return review, err
}

var publicationWake = make(chan struct{}, 1)

// QueuePublication commits the decision before returning. A restart scans
// the same publishing rows and verifies any already copied receipt.
func (v Viewer) QueuePublication(ctx context.Context, id uint, action string) (model.DatasetReview, error) {
	var r model.DatasetReview
	if !v.Admin || v.ID == 0 || id == 0 || action != "approve" && action != "retry" {
		return r, ErrAccess
	}
	db := global.GVA_DB.WithContext(ctx)
	lock := &reviewLocks[id%uint(len(reviewLocks))]
	if !lock.TryLock() {
		return r, errReviewState
	}
	defer lock.Unlock()
	from := "pending"
	if action == "retry" {
		from = "failed"
	}
	res := db.Model(&r).Where("id = ? AND status = ?", id, from).Updates(map[string]any{"status": "publishing", "reviewer_id": v.ID, "reason": ""})
	if res.Error != nil || db.First(&r, id).Error != nil {
		return r, errUnavailable
	}
	if res.RowsAffected != 1 && r.Status != "publishing" && r.Status != "approved" {
		return r, errReviewState
	}
	select {
	case publicationWake <- struct{}{}:
	default:
	}
	return r, nil
}

func RunPublications(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		ProcessPublications(ctx)
		select {
		case <-ctx.Done():
			return
		case <-publicationWake:
		case <-ticker.C:
		}
	}
}

func ProcessPublications(ctx context.Context) {
	db := global.GVA_DB.WithContext(ctx)
	retryPublicationCleanup(db)
	var ids []uint
	if db.Model(&model.DatasetReview{}).Where("status = ?", "publishing").Order("id").Pluck("id", &ids).Error != nil {
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		processPublication(ctx, db, id)
	}
}

func processPublication(ctx context.Context, db *gorm.DB, id uint) {
	lock := &reviewLocks[id%uint(len(reviewLocks))]
	lock.Lock()
	defer lock.Unlock()
	var r model.DatasetReview
	if db.Where("status = ?", "publishing").First(&r, id).Error != nil {
		return
	}
	result := "success"
	if err := publish(ctx, &r); err != nil {
		if ctx.Err() != nil {
			return
		}
		res := db.Model(&model.DatasetReview{}).Where("id = ? AND status = ?", id, "publishing").Updates(map[string]any{"status": "failed", "reason": err.Error()})
		if res.Error != nil || res.RowsAffected != 1 {
			return
		}
		result = "failure"
	}
	_ = audit.RecordSystem(system.ComputeEvent{Action: "dataset.publish", Policy: "dataset.v1", Target: fmt.Sprintf("review/%d", id), OwnerID: r.OwnerID, Result: result})
}

func (v Viewer) Decide(ctx context.Context, id uint, action, reason string) (model.DatasetReview, error) {
	var review model.DatasetReview
	if !v.Admin || v.ID == 0 || id == 0 {
		return review, ErrAccess
	}
	lock := &reviewLocks[id%uint(len(reviewLocks))]
	lock.Lock()
	defer lock.Unlock()
	db := global.GVA_DB.WithContext(ctx)
	if db.First(&review, id).Error != nil {
		return review, ErrAccess
	}
	review.ReviewerID = v.ID
	switch action {
	case "reject", "cancel":
		if (action == "reject" && review.Status != "pending") || (action == "cancel" && review.Status != "failed") {
			return review, errReviewState
		}
		reason = strings.TrimSpace(reason)
		if reason == "" || len(reason) > 2000 {
			return review, errors.New("请填写驳回或终止原因")
		}
		review.Status, review.Reason = "rejected", reason
		if action == "cancel" {
			review.Status = "cancelled"
		}
		// A process may have exited between copying and committing the receipt.
		if err := discardCopy(review.ID); err != nil {
			return review, err
		}
	case "approve", "retry":
		if review.Status == "approved" {
			return review, nil
		}
		if action == "approve" && review.Status != "pending" || action == "retry" && review.Status != "failed" {
			return review, errReviewState
		}
		if err := publish(ctx, &review); err == nil {
			return review, nil
		} else {
			review.Status, review.Reason, review.PublicVersionID = "failed", err.Error(), 0
		}
	default:
		return review, errReviewState
	}
	// A failed attempt keeps the original version pinned until retry or cancellation.
	// A lost database acknowledgement must not overwrite a committed approval.
	result := global.GVA_DB.WithContext(context.WithoutCancel(ctx)).Model(&review).
		Where("status IN ?", []string{"pending", "failed"}).Select("Status", "ReviewerID", "Reason").Updates(&review)
	if result.Error != nil || result.RowsAffected != 1 {
		return review, errUnavailable
	}
	if review.Status == "failed" {
		return review, errors.New(review.Reason)
	}
	return review, nil
}

func discardCopy(reviewID uint) error {
	dst, err := filemanager.OpenDatasets(model.DatasetPublic, 0, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errUnavailable
	}
	defer dst.Close()
	if dst.RemoveDatasetVersion(publicationID(reviewID)) != nil {
		return errUnavailable
	}
	return nil
}

func publish(ctx context.Context, r *model.DatasetReview) error {
	if !r.MoveOnPublish {
		return errors.New("旧申请约定保留私有原件，请终止后由申请人重新申请转为公开")
	}
	ctx, finish := filemanager.TrackPublication(ctx, "dataset", r.ID)
	defer finish()
	db := global.GVA_DB.WithContext(ctx)
	var original model.DatasetVersion
	var dataset model.Dataset
	if db.Where("owner_id = ? AND visibility = ? AND dataset_id = ? AND number = ?", r.OwnerID, model.DatasetPrivate, r.DatasetID, r.Number).First(&original, r.VersionID).Error != nil ||
		db.Where("owner_id = ? AND visibility = ?", r.OwnerID, model.DatasetPrivate).First(&dataset, r.DatasetID).Error != nil {
		return ErrAccess
	}
	viewer := Viewer{ID: r.OwnerID}
	mounts, err := viewer.mounts(db, model.DatasetPrivate, nil)
	if err != nil {
		return err
	}
	if len(mounts[original.Reference()]) != 0 {
		return errors.New("私有版本仍有实例挂载，请解除挂载后重试")
	}
	source, err := filemanager.OpenDatasetStorage(model.DatasetPrivate, r.OwnerID, false, original.Storage)
	if err != nil {
		return errUnavailable
	}
	defer source.Close()
	destination, err := instance.TransferTarget(ctx, "public", 0, 0)
	if err != nil {
		return instance.ErrStorageQuota
	}
	defer destination.Close()
	id := publicationID(r.ID)
	required := original.Size
	if existing, err := destination.OpenDatasetVersion(id); err == nil {
		existing.Close()
		required = 0 // CopyDatasetVersion verifies a previous, complete copy on replay.
	} else if errors.Is(err, os.ErrNotExist) {
		// The review lock excludes another publisher. Reclaim any interrupted
		// staging copy before checking capacity for a fresh copy.
		if err := destination.RemoveDatasetVersion(id); err != nil {
			return errUnavailable
		}
	} else {
		return errUnavailable
	}
	err = transfer.WithPublicSpace(ctx, required, func(ctx context.Context) error {
		if required == 0 {
			filemanager.SetPublicationStage(ctx, "verifying")
		} else {
			filemanager.SetPublicationStage(ctx, "copying")
		}
		return destination.CopyDatasetVersion(ctx, source, original.ID, id, original.Manifest)
	})
	if err != nil {
		if errors.Is(err, filemanager.ErrTransferContent) || errors.Is(err, filemanager.ErrExists) {
			return errors.New("数据集文件与版本清单不符，请核对原件和公开副本")
		}
		stage, _, _ := filemanager.PublicationStatus("dataset", r.ID)
		switch stage {
		case "checking":
			return errors.New("无法为数据集预留公开库空间，请检查硬配额和可用容量")
		case "verifying":
			return errors.New("无法校验已复制的数据集，请检查文件和存储权限")
		default:
			return errors.New("复制数据集失败，请检查磁盘剩余空间和读写权限")
		}
	}
	filemanager.SetPublicationStage(ctx, "registering")
	err = filemanager.WithDatasetMutation(func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			var d model.Dataset
			err := tx.Where("owner_id = 0 AND visibility = ? AND name = ?", model.DatasetPublic, r.Name).Limit(1).Find(&d).Error
			switch {
			case err != nil:
				return errUnavailable
			case d.ID == 0:
				d = model.Dataset{Visibility: model.DatasetPublic, Name: r.Name, OriginID: r.DatasetID}
			case d.OriginID != r.DatasetID:
				return errConflict
			}
			copy := newVersion(id, original.Number, original.Manifest)
			if err := register(tx, &d, &copy); err != nil {
				return err
			}
			r.Status, r.Reason, r.PublicVersionID = "approved", "", id
			if tx.Save(r).Error != nil {
				return errUnavailable
			}
			// Only this review is closed. Recheck all other references under
			// the mount lock before committing either catalog change.
			op, err := viewer.inspect(tx, r.DatasetID, original.ID)
			if err != nil {
				return err
			}
			return op.retire(tx)
		})
	})
	if errors.Is(err, errInUse) {
		_ = destination.RemoveDatasetVersion(id)
		return errors.New("私有版本仍有挂载、传输或其他公开申请，请解除挂载或处理相关任务后重试")
	} else if errors.Is(err, errConflict) {
		_ = destination.RemoveDatasetVersion(id)
	} else if err != nil {
		// The transaction may have committed. Leave the verified copy for
		// recovery under this review ID instead of unlinking a live version.
		return errUnavailable
	} else {
		// The committed tombstone also schedules a retry if storage is offline.
		_ = cleanup(db.WithContext(context.WithoutCancel(ctx)), dataset, []uint{original.ID})
	}
	return err
}
