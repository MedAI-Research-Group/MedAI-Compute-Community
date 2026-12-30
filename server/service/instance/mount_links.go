package instance

import (
	"context"
	"path"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/moby/moby/api/types/container"
	"go.uber.org/zap"
)

func resourceLinks(mounts []container.MountPoint) filemanager.MountLinks {
	var links filemanager.MountLinks
	for _, m := range mounts {
		if m.Type != "bind" || m.RW || m.Source == "" || path.Clean(m.Destination) != m.Destination {
			continue
		}
		switch {
		case strings.HasPrefix(m.Destination, "/datasets/"):
			links.Datasets = true
		case strings.HasPrefix(m.Destination, "/models/"):
			links.Models = true
		}
	}
	return links
}

// During provisioning the directory association has not been published yet.
// Use the reserved path and verify its pinned owner before touching any entry.
func prepareMountLinks(workspace string, uid int, links filemanager.MountLinks, apply func(*filemanager.Scope, filemanager.MountLinks) error) {
	scope, err := openWorkDirectory(workspace)
	if err == nil {
		defer scope.Close()
		if err = scope.BindOwner(uid); err == nil {
			err = apply(scope, links)
		}
	}
	if err != nil {
		global.GVA_LOG.Warn("准备工作目录挂载入口失败", zap.Error(err))
	}
}

// Reuse the status inspection on startup, restart and periodic reconciliation.
// A missing shortcut must never block scheduling or change mount permissions.
func reconcileMountLinks(ctx context.Context, inst *model.Instance, info container.InspectResponse) {
	links := resourceLinks(info.Mounts)
	if (!links.Datasets && !links.Models) || value(inst.WorkDirectoryID) == 0 || info.ID != value(inst.ContainerId) {
		return
	}
	scope, err := personalRuntimeWorkspace(ctx, inst, info)
	if err == nil {
		defer scope.Close()
		err = scope.EnsureMountLinks(links)
	}
	if err != nil {
		global.GVA_LOG.Warn("同步工作目录挂载入口失败", zap.Uint("instance", inst.ID), zap.Error(err))
	}
}
