package instance

import (
	"errors"
	"fmt"
	"slices"
	"strconv"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/moby/moby/api/types/container"
	"gorm.io/gorm"
)

var errModelMount = errors.New("模型版本绑定已变化，请修复原版本后重试")

func resolveModelMounts(db *gorm.DB, owner uint, ids []uint) ([]model.DatasetMount, error) {
	requested := make(map[string]bool, len(ids))
	for _, id := range ids {
		key := strconv.FormatUint(uint64(id), 10)
		if id == 0 || requested[key] {
			return nil, fmt.Errorf("模型版本 %d 无效或重复", id)
		}
		requested[key] = true
	}
	mounts, err := modellibrary.ResolveMounts(db, owner, ids)
	if err != nil {
		return nil, fmt.Errorf("请核对模型版本及权限：%w", err)
	}
	for _, m := range mounts {
		if !requested[m.Reference] {
			return nil, errModelMount
		}
		delete(requested, m.Reference)
	}
	if len(requested) != 0 {
		return nil, errModelMount
	}
	return mounts, nil
}

func verifyModelBindings(db *gorm.DB, owner uint, saved []model.DatasetMount) error {
	if len(saved) == 0 {
		return nil
	}
	ids := make([]uint, 0, len(saved))
	for _, m := range saved {
		id, err := strconv.ParseUint(m.Reference, 10, strconv.IntSize)
		if err != nil {
			return errModelMount
		}
		ids = append(ids, uint(id))
	}
	current, err := resolveModelMounts(db, owner, ids)
	if err != nil {
		return err
	}
	if !slices.Equal(current, saved) {
		return errModelMount
	}
	return nil
}

// Require an exact match. In particular, a missing bind must never fall
// through to an image directory and an unexpected writable bind is unsafe.
func verifyContainerMounts(actual []container.MountPoint, workspace string, resources []model.DatasetMount) error {
	expected := map[string]string{"/data": workspace}
	for _, m := range resources {
		if _, exists := expected[m.Target]; exists {
			return fmt.Errorf("挂载路径冲突：%s", m.Target)
		}
		expected[m.Target] = m.Source
	}
	for _, m := range actual {
		source, ok := expected[m.Destination]
		if !ok {
			return errMemberMounts
		}
		if m.Type != "bind" || m.Source != source || m.RW != (m.Destination == "/data") {
			return fmt.Errorf("%w，请修复 %s 的来源或读写权限", errMemberMounts, m.Destination)
		}
		delete(expected, m.Destination)
	}
	for target := range expected {
		return fmt.Errorf("%w，请修复缺失的挂载 %s", errMemberMounts, target)
	}
	return nil
}
