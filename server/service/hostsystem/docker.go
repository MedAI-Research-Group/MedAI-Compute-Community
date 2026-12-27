package hostsystem

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
)

type DockerStats struct {
	ImagesCount     int    `json:"imagesCount"`
	ImagesBytes     int64  `json:"imagesBytes"`
	ContainersCount int    `json:"containersCount"`
	ContainersBytes int64  `json:"containersBytes"`
	VolumesCount    int    `json:"volumesCount"`
	VolumesBytes    int64  `json:"volumesBytes"`
	BuildCacheCount int    `json:"buildCacheCount"`
	BuildCacheBytes int64  `json:"buildCacheBytes"`
	Unavailable     string `json:"unavailable,omitempty"`
}

func localDocker() (*client.Client, error) {
	return client.NewClientWithOpts(client.WithHost("unix:///var/run/docker.sock"), client.WithAPIVersionNegotiation())
}

func DockerDiskUsage(ctx context.Context) (DockerStats, error) {
	cli, err := localDocker()
	if err != nil {
		return DockerStats{}, err
	}
	defer cli.Close()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	usage, err := cli.DiskUsage(ctx, types.DiskUsageOptions{})
	if err != nil {
		return DockerStats{}, err
	}
	result := DockerStats{
		ImagesBytes: usage.LayersSize, ImagesCount: len(usage.Images),
		ContainersCount: len(usage.Containers), VolumesCount: len(usage.Volumes), BuildCacheCount: len(usage.BuildCache),
	}
	for _, container := range usage.Containers {
		result.ContainersBytes += max(0, container.SizeRw)
	}
	for _, volume := range usage.Volumes {
		if volume.UsageData != nil {
			result.VolumesBytes += max(0, volume.UsageData.Size)
		}
	}
	for _, cache := range usage.BuildCache {
		result.BuildCacheBytes += max(0, cache.Size)
	}
	return result, nil
}

type PruneResult struct {
	ImagesRemoved  int    `json:"imagesRemoved"`
	CachesRemoved  int    `json:"cachesRemoved"`
	ReclaimedBytes uint64 `json:"reclaimedBytes"`
}

var pruneLock sync.Mutex

func DockerPrune(ctx context.Context) (PruneResult, error) {
	if !pruneLock.TryLock() {
		return PruneResult{}, fmt.Errorf("Docker 清理正在进行")
	}
	defer pruneLock.Unlock()
	cli, err := localDocker()
	if err != nil {
		return PruneResult{}, fmt.Errorf("无法连接本地 Docker")
	}
	defer cli.Close()
	ctx, cancel := context.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	images, err := cli.ImagesPrune(ctx, filters.NewArgs(filters.Arg("dangling", "true")))
	if err != nil {
		return PruneResult{}, fmt.Errorf("无法清理 Docker 悬空镜像，请检查 Docker 服务")
	}
	result := PruneResult{ReclaimedBytes: images.SpaceReclaimed}
	for _, event := range images.ImagesDeleted {
		if event.Deleted != "" {
			result.ImagesRemoved++
		}
	}
	cache, err := cli.BuildCachePrune(ctx, types.BuildCachePruneOptions{})
	if err != nil {
		return result, fmt.Errorf("悬空镜像已检查，Docker 构建缓存清理失败")
	}
	result.ReclaimedBytes += cache.SpaceReclaimed
	result.CachesRemoved = len(cache.CachesDeleted)
	return result, nil
}
