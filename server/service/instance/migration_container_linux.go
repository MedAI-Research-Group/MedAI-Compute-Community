package instance

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/errdefs"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"gorm.io/gorm"
)

func (j *workspaceMigration) planContainer(db *gorm.DB) error {
	r := j.Before
	if !probeImageID.MatchString(j.Image) || j.DiskGiB < 1 || j.DiskGiB > math.MaxInt64>>30 {
		return errors.New("snapshot_required")
	}
	var inst model.Instance
	if db.First(&inst, r.Instance).Error != nil {
		return errors.New("missing_instance")
	}
	spec, err := storedInstanceSpec(db, inst)
	if err != nil || spec.CpuCores < 1 || spec.CpuCores > math.MaxInt64/1_000_000_000 || spec.MemoryGb < 1 || spec.MemoryGb > math.MaxInt64>>30 || spec.SupportMemorySplit || spec.DataDiskGb != 0 || spec.GpuCount != int64(len(inst.GPUDeviceIDs)) {
		return errors.New("spec_unverified")
	}
	spec.SystemDiskGb = j.DiskGiB
	j.Spec = &spec.ResourceSpec
	j.Name = fmt.Sprintf("medai-tianqi-migration-%d-%.16s", r.Instance, r.Approval)
	return nil
}

func (j *workspaceMigration) checkContainers(ctx context.Context, db *gorm.DB, apply bool) error {
	r := j.Before
	if r.inspectLegacy(ctx) != "" || !slices.Equal(r.Resolved, j.Before.Resolved) {
		return errors.New("legacy_container_changed")
	}
	if !apply && j.Replacement == "" {
		return nil
	}
	cli, err := localDiskClient()
	if err != nil {
		return errors.New("unknown_container")
	}
	defer cli.Close()
	id := j.Replacement
	if id == "" {
		id = j.Name
	}
	c, err := cli.ContainerInspect(ctx, id)
	if apply {
		limits, e := diskLimits(db)
		if e != nil {
			return errors.New("disk_limit")
		}
		limit, ok := limits[r.Owner]
		if !ok {
			limit = limits[0]
		}
		remaining, e := remainingSystemDiskExcept(db, r.Owner, limit, r.Instance)
		if e != nil || j.DiskGiB > remaining {
			return errors.New("disk_limit")
		}
	}
	if j.Replacement == "" && errdefs.IsNotFound(err) && apply {
		var node computenode.ComputeNode
		var inst model.Instance
		if !NetworkIsolationEnabled() || db.First(&node, r.Node).Error != nil || db.First(&inst, r.Instance).Error != nil {
			return errors.New("node_unverified")
		}
		config := dockerService.BuildContainerConfig(&imageregistry.ImageRegistry{Address: &j.Image}, instanceSpec{ResourceSpec: *j.Spec}, &node, j.Name)
		config.migrationPath = r.Path
		config.runtimeID = r.Target
		config.DatasetMounts = r.Resolved
		config.GPUDeviceIDs = inst.GPUDeviceIDs
		id, err = dockerService.CreateContainer(ctx, &node, config)
		if err != nil {
			return errors.New("replacement_failed")
		}
		c, err = cli.ContainerInspect(ctx, id)
	}
	if err != nil || c.ContainerJSONBase == nil || c.Config == nil || c.HostConfig == nil || c.State == nil || c.State.Status != "created" || c.State.Running ||
		c.Name != "/"+j.Name || j.Replacement != "" && c.ID != j.Replacement || c.Image != j.Image || c.Config.Labels["managed-by"] != "medai-tianqi" ||
		c.Config.Labels["instance"] != j.Name || c.Config.User != fmt.Sprintf("%d:%d", r.Target, r.Target) || !c.HostConfig.RestartPolicy.IsNone() ||
		c.HostConfig.NanoCPUs != j.Spec.CpuCores*1e9 || c.HostConfig.Memory != j.Spec.MemoryGb<<30 {
		return errors.New("replacement_changed")
	}
	var groups []string
	if len(r.Resolved) > 0 {
		groups = []string{strconv.Itoa(datasetReaderGID)}
	}
	if !slices.Equal(groups, c.HostConfig.GroupAdd) || len(c.Mounts) != len(r.Resolved)+1 {
		return errors.New("replacement_mounts")
	}
	expected := map[string]string{"/data": r.Path}
	for _, m := range r.Resolved {
		expected[m.Target] = m.Source
	}
	for _, m := range c.Mounts {
		if expected[m.Destination] == "" || m.Type != "bind" || m.Source != expected[m.Destination] || m.RW != (m.Destination == "/data") {
			return errors.New("replacement_mounts")
		}
		delete(expected, m.Destination)
	}
	if apply {
		if _, err := CheckNetworkIsolation(ctx, cli, c.ID); err != nil {
			return errors.New("network_unverified")
		}
		if verifyLayer(ctx, cli, c.ID, j.DiskGiB) != nil {
			return errors.New("disk_unverified")
		}
	}
	if j.Replacement == "" {
		j.Replacement = c.ID
		if db.Model(j).Update("replacement", c.ID).Error != nil {
			return errors.New("journal_failed")
		}
	}
	return nil
}

// A stale idle marker must not authorize exchanging a tree still reachable
// from an unrelated Docker container. Include stopped and unregistered binds.
func (j *workspaceMigration) exclusiveMounts(ctx context.Context) error {
	check, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cli, err := localDiskClient()
	if err != nil {
		return errors.New("docker_unverified")
	}
	defer cli.Close()
	containers, err := cli.ContainerList(check, container.ListOptions{All: true})
	if err != nil {
		return errors.New("docker_unverified")
	}
	for _, c := range containers {
		if c.ID == j.Before.Container || c.ID == j.Replacement {
			continue
		}
		if j.Name != "" && j.Replacement == "" && slices.Contains(c.Names, "/"+j.Name) && c.State == "created" && c.Labels["instance"] == j.Name {
			continue
		}
		for _, m := range c.Mounts {
			if m.Source == "" || !strings.HasPrefix(m.Source, "/") {
				continue
			}
			for _, p := range []string{j.Before.Path, j.Before.Stage} {
				if isWithin(p, m.Source) || isWithin(m.Source, p) {
					return errors.New("mount_in_use")
				}
			}
		}
	}
	return nil
}
