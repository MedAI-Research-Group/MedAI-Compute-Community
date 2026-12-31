package imageregistry

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
)

var imageID = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func verification(address *string) imageregistry.Verification {
	v, _ := readVerification(address)
	return v
}

// The second result distinguishes an absent per-image report from a broken
// report directory, an invalid report or an explicit verification failure.
func readVerification(address *string) (imageregistry.Verification, bool) {
	if address == nil || !imageID.MatchString(*address) {
		return imageregistry.Verification{Status: "legacy", Reason: "基础镜像，未验证训练环境"}, false
	}
	unknown := imageregistry.Verification{Digest: *address, Status: "unverified", Reason: "缺少独立引擎验证报告"}
	dir := os.Getenv("MEDAI_IMAGE_REPORT_DIR")
	if !filepath.IsAbs(dir) {
		return unknown, false
	}
	reports, err := os.OpenRoot(dir)
	if err != nil {
		return unknown, false
	}
	defer reports.Close()
	data, err := reports.ReadFile((*address)[7:] + ".json")
	if errors.Is(err, os.ErrNotExist) {
		return unknown, true
	}
	var v imageregistry.Verification
	unknown.Reason = "验证报告不可读、不完整或摘要不匹配"
	if err != nil || json.Unmarshal(data, &v) != nil || v.Digest != *address || v.CheckedAt == nil || v.CheckedAt.IsZero() {
		return unknown, false
	}
	if v.Status == "failed" && v.Reason != "" {
		return v, false
	}
	if v.Status != "passed" || v.NodeID == 0 || v.Python == "" || v.CUDA == "" || v.PyTorch == "" || v.MONAI == "" {
		return unknown, false
	}
	return v, false
}

// CheckExistingImage allows an existing private environment to keep its
// immutable image when switching devices. It does not certify it for training.
func CheckExistingImage(image string, nodeID uint) error {
	v, missing := readVerification(&image)
	if missing {
		return nil
	}
	if v.Status == "legacy" {
		return errors.New(v.Reason)
	}
	return checkReport(v, nodeID)
}

func validatePublication(row imageregistry.ImageRegistry) error {
	if row.Address == nil || !imageID.MatchString(*row.Address) {
		return errors.New("新版本须使用完整的 Docker 镜像 ID（sha256）")
	}
	if row.IsOnShelf != nil && *row.IsOnShelf {
		v := verification(row.Address)
		if v.Status != "passed" {
			return errors.New(v.Reason)
		}
	}
	return nil
}

// CheckImage re-reads the report at allocation time even when a selection was cached.
func CheckImage(row imageregistry.ImageRegistry, nodeID uint) error {
	return checkReport(verification(row.Address), nodeID)
}

func checkReport(v imageregistry.Verification, nodeID uint) error {
	if v.Status == "legacy" {
		return nil
	}
	if v.Status != "passed" {
		return errors.New(v.Reason)
	}
	if nodeID != v.NodeID {
		return errors.New("镜像未在所选节点验证")
	}
	return nil
}

// ImageOptions exposes no administrator notes or private registry fields.
func ImageOptions(ctx context.Context) ([]map[string]any, error) {
	rows, err := PublishedImages(ctx)
	if err != nil {
		return nil, err
	}
	options := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		options = append(options, map[string]any{"label": row.Name, "value": row.ID, "supportMemorySplit": row.SupportMemorySplit, "verification": row.Verification})
	}
	return options, nil
}

// PublishedImages applies the same checks for instance creation and inventory.
// The caller must select only public fields before returning data to members.
func PublishedImages(ctx context.Context) ([]imageregistry.ImageRegistry, error) {
	var rows []imageregistry.ImageRegistry
	db := global.GVA_DB.WithContext(ctx)
	if err := db.Where("is_on_shelf = ?", true).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	published := rows[:0]
	for _, row := range rows {
		v := verification(row.Address)
		if checkReport(v, v.NodeID) != nil {
			continue
		}
		row.Verification = v
		published = append(published, row)
	}
	return published, nil
}
