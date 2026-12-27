package instance

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
)

// CheckDatasetDirectory is called while file mutations and dataset provisioning are serialized.
func CheckDatasetDirectory(ctx context.Context, directory string) error {
	root := filemanager.DatasetRoot()
	if isWithin(directory, root) {
		return filemanager.ErrRestricted
	}
	var instances []instanceModel.Instance
	if err := global.GVA_DB.WithContext(ctx).Select("mounted_datasets", "dataset_mounts").
		Where("mounted_datasets IS NOT NULL AND mounted_datasets NOT IN ?", []string{"", "null", "[]"}).
		Find(&instances).Error; err != nil {
		return err
	}
	for _, instance := range instances {
		if len(instance.DatasetMounts) != 0 {
			for _, mounted := range instance.DatasetMounts {
				if isWithin(directory, mounted.Source) {
					return filemanager.ErrDatasetInUse
				}
			}
			continue
		}
		for _, mounted := range instance.MountedDatasets {
			if isWithin(directory, filepath.Join(root, filepath.FromSlash(mounted))) {
				return filemanager.ErrDatasetInUse
			}
		}
	}
	return nil
}

// CheckWorkspaceDirectory keeps workspace removal and rename in the directory lifecycle.
func CheckWorkspaceDirectory(directory string) error {
	root := configuredWorkspaceRoot()
	if root != "" && (isWithin(directory, root) || filepath.Dir(directory) == root &&
		strings.HasPrefix(filepath.Base(directory), workspaceContainerPrefix)) {
		return filemanager.ErrRestricted
	}
	return nil
}

type WorkspaceUsage struct {
	ID   uint    `json:"id"`
	Name *string `json:"name"`
	Path string  `json:"path"`
	filemanager.Usage
	Unavailable string `json:"unavailable,omitempty"`
}

func LocalWorkspaceUsage(ctx context.Context) ([]WorkspaceUsage, error) {
	result := []WorkspaceUsage{}
	if os.Getenv("EVAL_WORKSPACE_ROOT") == "" {
		return result, nil
	}
	var rows []instanceModel.Instance
	if err := global.GVA_DB.WithContext(ctx).Model(&instanceModel.Instance{}).
		Select("instance.id", "instance.name", "instance.container_name", "instance.work_directory_id").
		Joins("JOIN compute_node ON compute_node.id = instance.node_id AND compute_node.deleted_at IS NULL").
		Where("compute_node.docker_address = ?", "unix:///var/run/docker.sock").
		Order("instance.id").Find(&rows).Error; err != nil {
		return nil, err
	}
	node := computenode.ComputeNode{DockerAddress: new(string)}
	*node.DockerAddress = "unix:///var/run/docker.sock"
	for _, row := range rows {
		if row.ContainerName == nil {
			continue
		}
		name := workspaceDataPath(&node, *row.ContainerName)
		if row.WorkDirectoryID != nil {
			var d instanceModel.WorkDirectory
			if err := global.GVA_DB.WithContext(ctx).Select("path").First(&d, *row.WorkDirectoryID).Error; err != nil {
				return nil, err
			}
			if filepath.Dir(d.Path) != configuredWorkspaceRoot() || overlapsDatasetStorage(d.Path) {
				continue
			}
			name = d.Path
		}
		if name == "" {
			continue
		}
		stats := WorkspaceUsage{ID: row.ID, Name: row.Name, Path: name}
		scope, err := filemanager.OpenWorkspace(name)
		if err == nil {
			stats.Usage, err = scope.Usage(ctx)
			scope.Close()
		}
		if err != nil {
			stats.Unavailable = "工作区不存在、权限受限或扫描超时"
		}
		result = append(result, stats)
	}
	return result, nil
}

func populateWorkspaces(rows []InstanceWithUser, userID uint, admin bool) {
	if len(rows) == 0 || os.Getenv("EVAL_WORKSPACE_ROOT") == "" {
		return
	}
	var ids []uint
	for _, row := range rows {
		if row.WorkDirectoryID != nil {
			ids = append(ids, *row.WorkDirectoryID)
		}
	}
	visible := make(map[uint]bool, len(ids))
	if len(ids) > 0 {
		query := global.GVA_DB.Model(&instanceModel.WorkDirectory{}).Where("id IN ?", ids)
		if !admin {
			query = query.Where("owner_id = ?", userID)
		}
		var allowed []uint
		if err := query.Pluck("id", &allowed).Error; err == nil {
			for _, id := range allowed {
				visible[id] = true
			}
		}
	}
	var nodes []computenode.ComputeNode
	if err := global.GVA_DB.Select("id", "docker_address").Where("docker_address = ?", "unix:///var/run/docker.sock").Find(&nodes).Error; err != nil {
		return
	}
	local := make(map[int64]*computenode.ComputeNode, len(nodes))
	for i := range nodes {
		local[int64(nodes[i].ID)] = &nodes[i]
	}
	for i := range rows {
		row := &rows[i]
		if row.WorkDirectoryID != nil {
			row.HasWorkspace = visible[*row.WorkDirectoryID]
			continue
		}
		if row.NodeId == nil || row.ContainerName == nil || local[*row.NodeId] == nil {
			continue
		}
		dir := workspaceDataPath(local[*row.NodeId], *row.ContainerName)
		if dir != "" {
			info, err := os.Lstat(dir)
			row.HasWorkspace = err == nil && info.IsDir()
		}
	}
}
