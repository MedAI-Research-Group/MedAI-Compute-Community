package datasetlibrary

import (
	"context"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"gorm.io/gorm"
	"strconv"
)

type SSDInfo struct {
	Total     int64 `json:"total"`
	Available int64 `json:"available"`
	Private   int64 `json:"private"`
}

func ssdInfo(ctx context.Context, owner uint) *SSDInfo {
	if !filemanager.SSDReady() {
		return nil
	}
	free := transfer.DatasetSpace(ctx, "public", 0, "ssd")
	if free < 0 {
		return nil
	}
	out := &SSDInfo{Total: filemanager.SSDLimit, Available: free}
	if owner != 0 {
		out.Private = transfer.DatasetSpace(ctx, "private", owner, "ssd")
	}
	return out
}

func copied(v model.DatasetVersion) int64 {
	if v.StorageMove == "" {
		return 0
	}
	_, n, _ := filemanager.PublicationStatus("storage", v.ID)
	return n
}

// Check the exact version, including pre-catalog aliases and live private appends.
func StorageIdle(tx *gorm.DB, v model.DatasetVersion) error {
	var d model.Dataset
	if v.ID == 0 || v.DatasetID == 0 || tx.Where("owner_id=? AND visibility=?", v.OwnerID, v.Visibility).First(&d, v.DatasetID).Error != nil {
		return ErrAccess
	}
	viewer := Viewer{ID: v.OwnerID, Admin: true}
	aliases := map[string]string{}
	if v.InPlacePath != "" {
		aliases[v.InPlacePath] = v.Reference()
	}
	mounts, err := viewer.mounts(tx, v.Visibility, aliases)
	if err != nil || len(mounts[v.Reference()]) != 0 {
		return errInUse
	}
	jobs, err := activeTransfers(tx, d)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if j.BaseVersionID == v.ID || deliveryID(j.ID) == v.ID || j.ResourceID == strconv.FormatUint(uint64(d.ID), 10) {
			return errInUse
		}
	}
	var n int64
	if tx.Model(&model.DatasetReview{}).Where("version_id=? AND status IN ?", v.ID, openReviews).Count(&n).Error != nil || n != 0 {
		return errInUse
	}
	return nil
}
