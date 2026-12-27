package instance

import (
	"context"
	"slices"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestSwitchPublicationAndRollback(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err = db.AutoMigrate(&model.Instance{}); err != nil {
		t.Fatal(err)
	}
	saved := global.GVA_DB
	global.GVA_DB = db
	defer func() { global.GVA_DB = saved }()
	owner, node, dir, product := int64(2), int64(3), uint(4), int64(5)
	cid, nextID, state := "source", "candidate", "exited"
	source := model.Instance{UserId: &owner, NodeId: &node, WorkDirectoryID: &dir, SpecId: &product, SpecMode: model.SpecPreset, ContainerId: &cid, ContainerStatus: &state, SshPasswordCiphertext: []byte("opaque"), MountedDatasets: []string{"reference"}, ProvisionedSpec: &model.ResourceSpec{CpuCores: 4, MemoryGb: 8}}
	if err = db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	candidate := source
	candidate.SpecId = nil
	candidate.SpecMode = model.SpecCustom
	candidate.CustomGpuCount = 1
	candidate.ContainerId = &nextID
	candidate.ProvisionedSpec = &model.ResourceSpec{CpuCores: 12, MemoryGb: 24, GpuCount: 1}
	candidate.GPUDeviceIDs = []string{"device"}
	ctx := context.Background()
	if err = publishSwitch(ctx, cid, &candidate); err != nil {
		t.Fatal(err)
	}
	if err = publishSwitch(ctx, cid, &candidate); err == nil {
		t.Fatal("duplicate publication succeeded")
	}
	var current model.Instance
	if err = db.First(&current, source.ID).Error; err != nil || current.SpecId != nil || current.ProvisionedSpec == nil || current.ProvisionedSpec.GpuCount != 1 || current.CustomGpuCount != 1 || !slices.Equal(current.GPUDeviceIDs, candidate.GPUDeviceIDs) {
		t.Fatal("candidate not recorded", err)
	}
	if err = publishSwitch(ctx, nextID, &source); err != nil {
		t.Fatal(err)
	}
	var restored model.Instance
	if err = db.First(&restored, source.ID).Error; err != nil || *restored.ContainerId != cid || *restored.WorkDirectoryID != dir || *restored.UserId != owner || *restored.SpecId != product || restored.ProvisionedSpec.GpuCount != 0 || restored.CustomGpuCount != 0 || len(restored.GPUDeviceIDs) != 0 || !slices.Equal(restored.SshPasswordCiphertext, source.SshPasswordCiphertext) || !slices.Equal(restored.MountedDatasets, source.MountedDatasets) {
		t.Fatal("binding or metadata lost on rollback", err)
	}
}
