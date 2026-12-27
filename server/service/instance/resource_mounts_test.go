package instance

import (
	"slices"
	"strings"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
)

func TestResourceReaderGroups(t *testing.T) {
	dataset := model.DatasetMount{Target: "/datasets/public/1/v1"}
	weights := model.DatasetMount{Target: "/models/private/2/3"}
	if groups := resourceReaderGroups(nil); len(groups) != 0 {
		t.Fatalf("unexpected groups without resources: %v", groups)
	}
	for _, resources := range [][]model.DatasetMount{{dataset}, {weights}, {dataset, weights}} {
		if groups := resourceReaderGroups(resources); !slices.Equal(groups, []string{"999999"}) {
			t.Errorf("groups for %v = %v", resources, groups)
		}
	}
}

func TestStoredDatasetSelectionErrorHidesPaths(t *testing.T) {
	const host = "/host/private"
	stored := []model.DatasetMount{{Reference: host, Source: host}}
	err := filemanager.WithStoredDatasetDirectories(1, false, []string{host}, stored, func([]model.DatasetMount) error {
		t.Fatal("unexpected activation")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "没有访问旧数据集的权限") ||
		!strings.Contains(err.Error(), "第 1 个数据集绑定") || strings.Contains(err.Error(), host) {
		t.Fatalf("unexpected dataset diagnostic: %v", err)
	}
}
