package instance

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/product"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type GPUDefaults struct {
	PrivateUnlimited bool                  `json:"privateUnlimited,omitempty"`
	Current          *model.ComputeAmounts `json:"current"`
	Proposed         model.ComputeAmounts  `json:"proposed"`
	Overrides        []model.ComputeQuota  `json:"overrides"`
	Workspace        int64                 `json:"workspace"`
	Private          int64                 `json:"private"`
	Disk             int64                 `json:"disk"`
	Add              []product.ProductSpec `json:"add"`
	Existing         []product.ProductSpec `json:"existing"`
	Version          string                `json:"version"`
}

func PreviewGPUDefaults(db *gorm.DB) (GPUDefaults, error) {
	p := GPUDefaults{Proposed: model.ComputeAmounts{GPU: 1, CPU: 12, MemoryGiB: 24, Instances: 5, Running: 2}, Add: []product.ProductSpec{}, Overrides: []model.ComputeQuota{}}
	var quotas []model.ComputeQuota
	if err := db.Order("owner_id").Find(&quotas).Error; err != nil {
		return p, err
	}
	for _, q := range quotas {
		if q.OwnerID == 0 {
			p.Current = &q.ComputeAmounts
		} else {
			p.Overrides = append(p.Overrides, q)
		}
	}
	var storage []model.StorageLimit
	if err := db.Where("owner_id=0").Find(&storage).Error; err != nil {
		return p, err
	}
	for _, s := range storage {
		switch s.Kind {
		case "workspace":
			p.Workspace = s.LimitGiB
		case "private":
			p.Private = s.LimitGiB
		}
	}
	var disk model.SystemDiskLimit
	if unlimitedLibrary("private") {
		p.Private, p.PrivateUnlimited = 0, true
	}
	if err := db.Where("owner_id=0").Find(&disk).Error; err != nil {
		return p, err
	}
	p.Disk = disk.LimitGiB
	if err := db.Order("id").Find(&p.Existing).Error; err != nil {
		return p, err
	}
	names := map[string]bool{}
	for _, spec := range p.Existing {
		if spec.Name != nil {
			names[*spec.Name] = true
		}
	}
	for gpu, name := range []string{"无卡开发", "单卡训练", "双卡训练"} {
		if names[name] {
			continue
		}
		cards := int64(gpu)
		cpu := []int64{4, 12, 24}[gpu]
		mem, diskSize, anyModel, on := cpu*2, int64(20), "", true
		p.Add = append(p.Add, product.ProductSpec{Name: &name, GpuModel: &anyModel, GpuCount: &cards, CpuCores: &cpu, MemoryGb: &mem, SystemDiskGb: &diskSize, IsOnShelf: &on})
	}
	b, err := json.Marshal(p)
	p.Version = fmt.Sprintf("%x", sha256.Sum256(b))
	return p, err
}

// SaveGPUDefaults runs inside the caller's transaction and quota locks.
// Existing presets and individual limits are never rewritten.
func SaveGPUDefaults(tx *gorm.DB, actor uint, version string, workspace int64) error {
	p, err := PreviewGPUDefaults(tx)
	if err != nil {
		return err
	}
	if p.Version != version || workspace < 200 || workspace > 500 {
		return errors.New("请重新预览并确认工作目录额度为 200～500 GiB")
	}
	audit, err := json.Marshal(struct {
		Before       GPUDefaults
		WorkspaceGiB int64
	}{p, workspace})
	if err != nil {
		return err
	}
	rows := []any{
		&model.ComputeQuota{ComputeAmounts: p.Proposed},
		&model.SystemDiskLimit{LimitGiB: 100},
		&model.StorageLimit{Kind: "workspace", LimitGiB: workspace},
	}
	if !p.PrivateUnlimited {
		rows = append(rows, &model.StorageLimit{Kind: "private", LimitGiB: 100})
	}
	for _, row := range rows {
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(row).Error; err != nil {
			return err
		}
	}
	if len(p.Add) > 0 {
		if err := tx.Create(&p.Add).Error; err != nil {
			return err
		}
	}
	return tx.Create(&model.GPUGrantEvent{ActorID: actor, Action: "defaults", Reason: string(audit)}).Error
}
