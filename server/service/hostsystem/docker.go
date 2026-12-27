package hostsystem

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/moby/moby/client"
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

func localDocker() (*engine.Client, error) {
	return engine.New(client.WithHost("unix:///var/run/docker.sock"))
}

func DockerDiskUsage(ctx context.Context) (DockerStats, error) {
	cli, err := localDocker()
	if err != nil {
		return DockerStats{}, err
	}
	defer cli.Close()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	usage, err := cli.DiskUsage(ctx, client.DiskUsageOptions{})
	if err != nil {
		return DockerStats{}, err
	}
	return DockerStats{
		ImagesCount: int(usage.Images.TotalCount), ImagesBytes: usage.Images.TotalSize,
		ContainersCount: int(usage.Containers.TotalCount), ContainersBytes: usage.Containers.TotalSize,
		VolumesCount: int(usage.Volumes.TotalCount), VolumesBytes: usage.Volumes.TotalSize,
		BuildCacheCount: int(usage.BuildCache.TotalCount), BuildCacheBytes: usage.BuildCache.TotalSize,
	}, nil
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
	images, err := cli.ImagePrune(ctx, client.ImagePruneOptions{Filters: client.Filters{}.Add("dangling", "true")})
	if err != nil {
		return PruneResult{}, fmt.Errorf("无法清理 Docker 悬空镜像，请检查 Docker 服务")
	}
	result := PruneResult{ReclaimedBytes: images.Report.SpaceReclaimed}
	for _, event := range images.Report.ImagesDeleted {
		if event.Deleted != "" {
			result.ImagesRemoved++
		}
	}
	cache, err := cli.BuildCachePrune(ctx, client.BuildCachePruneOptions{})
	if err != nil {
		return result, fmt.Errorf("悬空镜像已检查，Docker 构建缓存清理失败")
	}
	result.ReclaimedBytes += cache.Report.SpaceReclaimed
	result.CachesRemoved = len(cache.Report.CachesDeleted)
	return result, nil
}
