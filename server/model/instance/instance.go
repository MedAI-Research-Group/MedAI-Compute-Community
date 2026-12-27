// 自动生成模板Instance
package instance

import (
	"github.com/flipped-aurora/gin-vue-admin/server/global"
)

// 实例管理 结构体  Instance
type Instance struct {
	global.GVA_MODEL

	MigratedLegacy    bool   `json:"-" gorm:"<-:update"`
	CreationRequestID string `json:"-" gorm:"size:64;index"`

	ImageId               *int64  `json:"imageId" form:"imageId" gorm:"comment:镜像ID;column:image_id;" binding:"required"`               //镜像
	SpecId                *int64  `json:"specId" form:"specId" gorm:"comment:产品规格ID;column:spec_id;"`                                   //产品规格
	UserId                *int64  `json:"userId" form:"userId" gorm:"comment:用户ID;column:user_id;"`                                     //用户
	NodeId                *int64  `json:"nodeId" form:"nodeId" gorm:"comment:算力节点ID;column:node_id;" binding:"required"`                //算力节点
	ContainerId           *string `json:"containerId" form:"containerId" gorm:"comment:Docker容器ID;column:container_id;size:255;"`       //Docker容器
	ContainerName         *string `json:"containerName" form:"containerName" gorm:"comment:Docker容器名称;column:container_name;size:255;"` //Docker容器名称
	Name                  *string `json:"name" form:"name" gorm:"comment:实例名称;column:name;size:255;" binding:"required"`                //实例名称
	ContainerStatus       *string `json:"containerStatus" form:"containerStatus" gorm:"comment:容器状态;column:container_status;size:50;"`  //容器状态
	SshAuthVersion        uint64  `json:"-" gorm:"column:ssh_auth_version"`
	SshAuthMode           string  `json:"sshAuthMode" gorm:"column:ssh_auth_mode;size:16"`
	SshPasswordHash       string  `json:"-" gorm:"column:ssh_password_hash;type:varchar(255)"`
	SshPasswordCiphertext []byte  `json:"-" gorm:"column:ssh_password_ciphertext"`
	SpecMode              string  `json:"specMode" form:"mode" gorm:"size:16;default:preset"`
	CustomSpec
	MountedDatasets []string       `json:"mountedDatasets" gorm:"type:text;serializer:json"`
	ModelVersionIDs []uint         `json:"-" gorm:"-"`
	ModelMounts     []DatasetMount `json:"-" gorm:"type:text;serializer:json"`
	DatasetMounts   []DatasetMount `json:"-" gorm:"type:text;serializer:json"`
	WorkDirectoryID *uint          `json:"-" gorm:"index"`
	ProvisionedSpec *ResourceSpec  `json:"-" gorm:"type:text;serializer:json"`
	GPUDeviceIDs    []string       `json:"-" gorm:"type:text;serializer:json;column:gpu_device_ids"`
	// 监控度量字段（定时任务每30秒刷新）
	CpuUsagePercent    *float64 `json:"cpuUsagePercent" form:"cpuUsagePercent" gorm:"comment:CPU使用率百分比;column:cpu_usage_percent;"`
	MemoryUsagePercent *float64 `json:"memoryUsagePercent" form:"memoryUsagePercent" gorm:"comment:内存使用率百分比;column:memory_usage_percent;"`
	GpuMemoryUsageRate *float64 `json:"gpuMemoryUsageRate" form:"gpuMemoryUsageRate" gorm:"comment:GPU显存使用率百分比;column:gpu_memory_usage_rate;"`
	Remark             *string  `json:"remark" form:"remark" gorm:"comment:备注信息;column:remark;size:1000;"` //备注
}

const (
	SSHAuthPassword = "password"
	SSHAuthKey      = "key"
	SSHAuthBoth     = "both"
)

func ValidSSHAuthMode(mode string) bool {
	return mode == SSHAuthPassword || mode == SSHAuthKey || mode == SSHAuthBoth
}

// Legacy instances require both a registered key and a password.
func EffectiveSSHAuthMode(mode string) string {
	if mode == "" {
		return SSHAuthBoth
	}
	return mode
}

const (
	SpecPreset = "preset"
	SpecCustom = "custom"
)

type CustomSpec struct {
	CustomSpecName           string `json:"customSpecName" form:"name" gorm:"size:255"`
	CustomCpuCores           int64  `json:"customCpuCores" form:"cpuCores"`
	CustomMemoryGb           int64  `json:"customMemoryGb" form:"memoryGb"`
	CustomGpuModel           string `json:"customGpuModel" form:"gpuModel" gorm:"size:255"`
	CustomGpuCount           int64  `json:"customGpuCount" form:"gpuCount"`
	CustomMemoryCapacity     int64  `json:"customMemoryCapacity" form:"memoryCapacity"`
	CustomSystemDiskGb       int64  `json:"customSystemDiskGb" form:"systemDiskGb"`
	CustomDataDiskGb         int64  `json:"customDataDiskGb" form:"dataDiskGb"`
	CustomSupportMemorySplit bool   `json:"customSupportMemorySplit" form:"supportMemorySplit"`
}

type ResourceSpec struct {
	Name               string  `json:"name"`
	CpuCores           int64   `json:"cpuCores"`
	MemoryGb           int64   `json:"memoryGb"`
	GpuModel           string  `json:"gpuModel"`
	GpuCount           int64   `json:"gpuCount"`
	MemoryCapacity     int64   `json:"memoryCapacity"`
	SystemDiskGb       int64   `json:"systemDiskGb"`
	DataDiskGb         int64   `json:"dataDiskGb"`
	SupportMemorySplit bool    `json:"supportMemorySplit"`
	PricePerHour       float64 `json:"pricePerHour"`
}

// TableName 实例管理 Instance自定义表名 instance
func (Instance) TableName() string {
	return "instance"
}
