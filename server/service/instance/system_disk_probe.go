package instance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"time"

	"github.com/containerd/errdefs"
	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// A driver name or echoed StorageOpt does not prove quota enforcement. The
// operator supplies a trusted, immutable local BusyBox image; never pull it.
var probeImageID = regexp.MustCompile("^sha256:[a-f0-9]{64}$")
var probeSlot = make(chan struct{}, 1)

func localDiskClient() (*engine.Client, error) {
	address := localDockerAddress
	return dockerService.CreateDockerClient(&computenode.ComputeNode{DockerAddress: &address})
}

func SystemDiskReady(ctx context.Context) error {
	return diskUnavailable(checkSystemDisk(ctx))
}

func checkSystemDisk(ctx context.Context) error {
	image := os.Getenv("MEDAI_SYSTEM_DISK_PROBE_IMAGE")
	if !probeImageID.MatchString(image) {
		return errors.New("系统盘硬限制未验证，请配置 MEDAI_SYSTEM_DISK_PROBE_IMAGE 为本地 BusyBox 镜像的完整 sha256 ID")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	select {
	case probeSlot <- struct{}{}:
		defer func() { <-probeSlot }()
	case <-ctx.Done():
		return errors.New("系统盘探测超时，请稍后重试")
	}
	cli, err := localDiskClient()
	if err != nil {
		return errors.New("系统盘探测失败，请检查本地 Docker 连接")
	}
	defer cli.Close()
	return probeSystemDisk(ctx, cli, image)
}

func probeSystemDisk(ctx context.Context, cli *engine.Client, image string) (err error) {
	systemInfo, err := cli.Info(ctx, client.InfoOptions{})
	info := systemInfo.Info
	if err != nil {
		return errors.New("系统盘探测失败，请检查 Docker 服务和套接字权限")
	}
	if !hasSystemDiskQuota(info.Driver, info.DriverStatus) {
		return fmt.Errorf("当前 Docker 驱动 %s 未通过系统盘检查，请选择支持硬配额的节点（如启用项目配额的 overlay2 / XFS）", info.Driver)
	}
	details, err := cli.ImageInspect(ctx, image)
	if err != nil || details.ID != image || details.Config == nil || len(details.Config.Volumes) != 0 {
		return errors.New("系统盘探测镜像不可用，请检查本地 BusyBox 镜像 ID 且不要声明卷")
	}
	// XFS project quotas can return ENOSPC. Check the layer's reported size
	// and remaining space as well as the error, then verify write recovery.
	const script = `set -eu
cd /tmp
set -- $(/bin/busybox stat -f -c '%b %S %a' .)
test "$#" -eq 3 && test "$(($1 * $2))" -eq 16777216 || exit 3
test "$(($3 * $2))" -ge 15728640
dd if=/dev/zero of=fill bs=1048576 count=12 2>/dev/null
if msg=$(dd if=/dev/zero of=extra bs=1048576 count=8 2>&1); then exit 1; fi
case "$msg" in *"Disk quota exceeded"*|*"No space left on device"*) ;; *) exit 2 ;; esac
set -- $(/bin/busybox stat -f -c '%a %S' .)
test "$#" -eq 2 && test "$(($1 * $2))" -lt 1048576 || exit 4
test "$(wc -c <fill)" -eq 12582912
rm fill extra
dd if=/dev/zero of=again bs=1048576 count=1 2>/dev/null`
	config := &container.Config{Image: image, Entrypoint: []string{"/bin/sh", "-c"}, Cmd: []string{script}, User: "65534:65534", NetworkDisabled: true, Env: []string{"LC_ALL=C"}, Labels: map[string]string{"medai-system-disk-probe": "true"}}
	host := &container.HostConfig{StorageOpt: map[string]string{"size": "16M"}, NetworkMode: "none", CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges=true"}, Resources: container.Resources{Memory: 64 << 20, NanoCPUs: 1e9}}
	created, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{Config: config, HostConfig: host})
	if err != nil {
		return errors.New("Docker 拒绝系统盘限额，请检查存储驱动、项目配额与可用空间")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if e := cli.Remove(cleanup, created.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); e != nil && !errdefs.IsNotFound(e) {
			err = errors.Join(err, errors.New("系统盘探测容器清理失败，请管理员核对 medai-system-disk-probe 标签"))
		}
	}()
	if _, err := cli.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		return errors.New("系统盘探测启动失败，请检查 Docker 与探测镜像")
	}
	wait := cli.ContainerWait(ctx, created.ID, client.ContainerWaitOptions{Condition: container.WaitConditionNotRunning})
	select {
	case result, ok := <-wait.Result:
		if ok && result.StatusCode == 0 && result.Error == nil {
			return nil
		}
		return errors.New("系统盘写满拒绝或清理恢复验证失败，请核对存储硬配额和剩余空间")
	case <-wait.Error:
		return errors.New("无法核实系统盘探测结果，请检查 Docker 服务")
	case <-ctx.Done():
		return errors.New("系统盘写入验证超时，请检查存储状态")
	}
}

func verifyLayer(ctx context.Context, cli *engine.Client, id string, size int64) error {
	details, err := cli.Inspect(ctx, id)
	if err != nil || details.HostConfig == nil || details.HostConfig.StorageOpt["size"] != fmt.Sprintf("%dG", size) {
		return diskUnavailable(errors.New("系统盘限额未按申请生效，请管理员检查 Docker 存储配置"))
	}
	if quotaEnabled() && !protectedStorageProfile(details.HostConfig.SecurityOpt) {
		return ErrStorageQuota
	}
	return nil
}
