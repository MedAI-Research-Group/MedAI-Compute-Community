package instance

import (
	"context"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/containerd/errdefs"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/product"
	"gorm.io/gorm"
)

type instanceSpec struct {
	model.ResourceSpec
	onShelf bool
	mode    string
}

func validateComputeSize(cpu, memory int64) error {
	if cpu < 1 || cpu > math.MaxInt64/1_000_000_000 {
		return fmt.Errorf("CPU 核数必须为有效的正整数")
	}
	if memory < 1 || memory > math.MaxInt64/(1<<30) {
		return fmt.Errorf("内存 GB 必须为有效的正整数")
	}
	return nil
}

func resolveInstanceSpec(db *gorm.DB, inst model.Instance) (instanceSpec, error) {
	switch inst.SpecMode {
	case model.SpecCustom:
		custom := inst.CustomSpec
		if err := validateComputeSize(custom.CustomCpuCores, custom.CustomMemoryGb); err != nil {
			return instanceSpec{}, err
		}
		if custom.CustomGpuCount < 0 || custom.CustomGpuCount > math.MaxInt32 ||
			custom.CustomMemoryCapacity < 0 || custom.CustomSystemDiskGb < 0 || custom.CustomDataDiskGb < 0 {
			return instanceSpec{}, fmt.Errorf("GPU 数量、显存和磁盘容量必须为有效的非负整数")
		}
		if custom.CustomGpuCount == 0 && (custom.CustomMemoryCapacity > 0 || custom.CustomSupportMemorySplit) {
			return instanceSpec{}, fmt.Errorf("配置显存或切分前，请先指定 GPU 数量")
		}
		if custom.CustomSupportMemorySplit && custom.CustomMemoryCapacity == 0 {
			return instanceSpec{}, fmt.Errorf("显存切分需要填写单卡显存")
		}
		spec := instanceSpec{
			ResourceSpec: model.ResourceSpec{
				Name:               strings.TrimSpace(custom.CustomSpecName),
				CpuCores:           custom.CustomCpuCores,
				MemoryGb:           custom.CustomMemoryGb,
				GpuModel:           strings.TrimSpace(custom.CustomGpuModel),
				GpuCount:           custom.CustomGpuCount,
				MemoryCapacity:     custom.CustomMemoryCapacity,
				SystemDiskGb:       custom.CustomSystemDiskGb,
				DataDiskGb:         custom.CustomDataDiskGb,
				SupportMemorySplit: custom.CustomSupportMemorySplit,
			},
			onShelf: true,
			mode:    model.SpecCustom,
		}
		if utf8.RuneCountInString(spec.Name) > 255 || utf8.RuneCountInString(spec.GpuModel) > 255 {
			return instanceSpec{}, fmt.Errorf("规格名称和 GPU 型号最多 255 个字符")
		}
		return spec, nil
	case "", model.SpecPreset:
		if inst.SpecId == nil || *inst.SpecId <= 0 {
			return instanceSpec{}, fmt.Errorf("请选择产品规格")
		}
		var preset product.ProductSpec
		// Existing containers retain their reservation when a preset is retired.
		if err := db.Unscoped().First(&preset, *inst.SpecId).Error; err != nil {
			return instanceSpec{}, fmt.Errorf("获取产品规格信息失败: %w", err)
		}
		gpus := max(0, value(preset.GpuCount))
		memory := max(0, value(preset.MemoryCapacity))
		if gpus > 0 {
			perCard := memory / gpus
			if memory%gpus != 0 {
				perCard++
			}
			memory = perCard
		}
		return instanceSpec{
			ResourceSpec: model.ResourceSpec{
				Name:               value(preset.Name),
				CpuCores:           max(0, value(preset.CpuCores)),
				MemoryGb:           max(0, value(preset.MemoryGb)),
				GpuModel:           value(preset.GpuModel),
				GpuCount:           gpus,
				MemoryCapacity:     memory,
				SystemDiskGb:       max(0, value(preset.SystemDiskGb)),
				DataDiskGb:         max(0, value(preset.DataDiskGb)),
				SupportMemorySplit: value(preset.SupportMemorySplit),
			},
			onShelf: !preset.DeletedAt.Valid && value(preset.IsOnShelf),
			mode:    model.SpecPreset,
		}, nil
	default:
		return instanceSpec{}, fmt.Errorf("配置规格模式无效")
	}
}

func storedInstanceSpec(db *gorm.DB, inst model.Instance) (instanceSpec, error) {
	if inst.ProvisionedSpec != nil {
		mode := inst.SpecMode
		if mode == "" {
			mode = model.SpecPreset
		}
		return instanceSpec{ResourceSpec: *inst.ProvisionedSpec, mode: mode}, nil
	}
	return resolveInstanceSpec(db, inst)
}

// recordLegacySpec preserves the effective limits of containers created before snapshots existed.
func recordLegacySpec(ctx context.Context, db *gorm.DB, inst *model.Instance, node *computenode.ComputeNode) (instanceSpec, error) {
	spec, err := inspectInstanceSpec(ctx, db, inst, node)
	if err != nil || inst.ProvisionedSpec != nil {
		return spec, err
	}
	inst.ProvisionedSpec = &spec.ResourceSpec
	err = db.Model(inst).Select("ProvisionedSpec", "GPUDeviceIDs").Updates(inst).Error
	return spec, err
}

func inspectInstanceSpec(ctx context.Context, db *gorm.DB, inst *model.Instance, node *computenode.ComputeNode) (instanceSpec, error) {
	spec, err := storedInstanceSpec(db, *inst)
	if err != nil || inst.ProvisionedSpec != nil {
		return spec, err
	}
	if id := value(inst.ContainerId); id != "" && node != nil {
		cli, err := dockerService.CreateDockerClient(node)
		if err != nil {
			return spec, err
		}
		defer cli.Close()
		details, err := cli.Inspect(ctx, id)
		if err != nil && !errdefs.IsNotFound(err) {
			return spec, err
		}
		if err == nil && details.HostConfig != nil {
			config := details.HostConfig
			if config.NanoCPUs > 0 {
				spec.CpuCores = 1 + (config.NanoCPUs-1)/1_000_000_000
			}
			if config.Memory > 0 {
				spec.MemoryGb = 1 + (config.Memory-1)/(1<<30)
			}
			spec.SystemDiskGb = 0
			if size := parseBytes(config.StorageOpt["size"]); size > 0 {
				spec.SystemDiskGb = 1 + (size-1)/(1<<30)
			}
			spec.DataDiskGb = 0
			spec.GpuCount = 0
			for _, devices := range config.DeviceRequests {
				if devices.Driver != "nvidia" {
					continue
				}
				inst.GPUDeviceIDs = append(inst.GPUDeviceIDs, devices.DeviceIDs...)
				if devices.Count < 0 {
					spec.GpuCount = value(node.GpuCount)
				} else if len(devices.DeviceIDs) == 0 {
					spec.GpuCount = int64(devices.Count)
				}
			}
			if len(inst.GPUDeviceIDs) > 0 {
				spec.GpuCount = int64(len(inst.GPUDeviceIDs))
			}
		}
	}
	return spec, nil
}

// UpdateProductSpec preserves references to the previous preset before editing its values.
func UpdateProductSpec(ctx context.Context, preset product.ProductSpec) error {
	provisionMu.Lock()
	defer provisionMu.Unlock()

	db := global.GVA_DB.WithContext(ctx)
	var linked []model.Instance
	if err := db.Where("spec_id = ? AND provisioned_spec IS NULL", preset.ID).Find(&linked).Error; err != nil {
		return err
	}
	for _, inst := range linked {
		var node *computenode.ComputeNode
		if inst.NodeId != nil && value(inst.ContainerId) != "" {
			node = new(computenode.ComputeNode)
			if err := db.Unscoped().First(node, *inst.NodeId).Error; err != nil {
				return err
			}
		}
		if _, err := recordLegacySpec(ctx, db, &inst, node); err != nil {
			return fmt.Errorf("无法核对实例 %d 的规格: %w", inst.ID, err)
		}
	}
	return db.Model(&product.ProductSpec{}).Where("id = ?", preset.ID).Updates(&preset).Error
}

func (s instanceSpec) label() string {
	if s.mode == model.SpecPreset {
		return s.Name
	}
	name := s.Name
	if name == "" {
		name = "自定义"
	}
	description := fmt.Sprintf("%d核 / %dGB 内存", s.CpuCores, s.MemoryGb)
	if s.GpuCount > 0 {
		gpuModel := s.GpuModel
		if gpuModel == "" {
			gpuModel = "GPU"
		}
		description += fmt.Sprintf(" / %s × %d", gpuModel, s.GpuCount)
		if s.MemoryCapacity > 0 {
			description += fmt.Sprintf(" · %dGB/卡", s.MemoryCapacity)
		}
	}
	return fmt.Sprintf("%s (%s)", name, description)
}

func (inst *InstanceWithUser) populateSpec(db *gorm.DB) {
	if inst.SpecMode == "" {
		inst.SpecMode = model.SpecPreset
	}
	if spec, err := storedInstanceSpec(db, inst.Instance); err == nil {
		if spec.Name == "" && spec.mode == model.SpecCustom {
			spec.Name = spec.label()
		}
		inst.Spec = &spec
	}
}

func value[T any](v *T) T {
	if v != nil {
		return *v
	}
	var zero T
	return zero
}
