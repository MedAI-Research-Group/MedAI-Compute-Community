package instance

import (
	"errors"
	"fmt"
	"slices"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/moby/moby/api/types/container"
	"gorm.io/gorm"
)

var errModelMount = errors.New("模型版本绑定已变化，请修复原版本后重试")

func verifyModelBindings(db *gorm.DB, owner uint, saved []model.DatasetMount) error {
	if len(saved) == 0 {
		return nil
	}
	ids := make([]uint, 0, len(saved))
	for _, m := range saved {
		id, ok := model.ModelVersionID(m.Reference)
		if !ok {
			return errModelMount
		}
		ids = append(ids, id)
	}
	current, err := modellibrary.ResolveMounts(db, owner, ids)
	if err != nil {
		return fmt.Errorf("%w：%w", errModelMount, err)
	}
	for i, m := range current {
		if m.Visibility == model.DatasetPrivate && m.Source != saved[i].Source {
			if filemanager.CheckLiveSource(m.Source, saved[i].Source, ids[i]) != nil {
				return errModelMount
			}
			current[i].Source = saved[i].Source
		}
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
