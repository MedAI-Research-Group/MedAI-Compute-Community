package instance

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"maps"
	"math/bits"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

var errSwitchLayer = errors.New("系统盘包含无法安全迁移的删除、特殊文件或权限变更，已保留原环境")

// Filter the exported filesystem against Docker's writable-layer diff. No
// archive is extracted on the host, and bind mounts are never replayed.
func copySwitchLayer(src io.Reader, dst io.Writer, changes []container.FilesystemChange, uid int) error {
	return streamSwitchLayer(context.Background(), src, dst, changes, uid, make(map[string]layerEntry), 0)
}

var (
	driverLibrary      = regexp.MustCompile(`^(libcuda|libcudadebugger|libnvidia-(cfg|fmdrv|imex|ml|nvvm|nvvm70|opencl|pkcs11(-openssl3)?|ptxjitcompiler|tileiras))\.so(\.[0-9]+)*$`)
	driverFirmware     = regexp.MustCompile(`^usr/lib/firmware/nvidia/[0-9]+(\.[0-9]+)+/(gsp_[a-z0-9]+|ucodes_(ga10x|tu10x))\.bin$`)
	driverLoaderConfig = regexp.MustCompile(`^etc/ld\.so\.conf\.d/zz-nvcr-[0-9]{1,10}\.conf$`)
)

// NVIDIA's runtime leaves empty mount points, library aliases and ldconfig
// caches in the stopped source. Never carry these into the target image.
func gpuRuntimeArtifact(name string, h *tar.Header, kind container.ChangeType) bool {
	if h.Uid != 0 || h.Gid != 0 || h.Mode&07000 != 0 || len(h.Xattrs) != 0 {
		return false
	}
	if name == "etc/ld.so.cache" || name == "var/cache/ldconfig/aux-cache" {
		return kind == container.ChangeModify && h.Typeflag == tar.TypeReg && (h.Mode == 0644 || h.Mode == 0600)
	}
	if kind != container.ChangeAdd || h.Size != 0 {
		return false
	}
	switch name {
	case "usr/bin/nvidia-smi", "usr/bin/nvidia-debugdump", "usr/bin/nvidia-persistenced", "usr/bin/nvidia-cuda-mps-control", "usr/bin/nvidia-cuda-mps-server", "usr/bin/nvidia-xconfig":
		return h.Typeflag == tar.TypeReg && (h.Mode == 0755 || h.Mode == 0644)
	case "etc/OpenCL/vendors/nvidia.icd", "run/nvidia-persistenced/socket":
		return h.Typeflag == tar.TypeReg && h.Mode == 0644
	}
	if driverFirmware.MatchString(name) {
		return h.Typeflag == tar.TypeReg && h.Mode == 0644
	}
	if path.Dir(name) != "usr/lib/x86_64-linux-gnu" || !driverLibrary.MatchString(path.Base(name)) {
		return false
	}
	if h.Typeflag == tar.TypeSymlink {
		base, _, _ := strings.Cut(path.Base(name), ".so")
		return driverLibrary.MatchString(h.Linkname) && strings.HasPrefix(h.Linkname, base+".so.") && h.Linkname != path.Base(name)
	}
	return h.Typeflag == tar.TypeReg && h.Mode == 0644
}

// Only skip exact NVIDIA-generated configs. Never ignore arbitrary loader
// paths or application settings by filename.
func gpuRuntimeConfig(name string, h *tar.Header, kind container.ChangeType, src io.Reader, sourceGPUs int) bool {
	if kind != container.ChangeAdd || h.Typeflag != tar.TypeReg || h.Uid != 0 || h.Gid != 0 || len(h.Xattrs) != 0 {
		return false
	}
	switch {
	case h.Mode == 0644 && driverLoaderConfig.MatchString(name):
		const want = "/lib/x86_64-linux-gnu\n/usr/lib/x86_64-linux-gnu\n/lib\n/usr/lib\n"
		if h.Size != int64(len(want)) {
			return false
		}
		var buf [len(want)]byte
		_, err := io.ReadFull(src, buf[:])
		return err == nil && string(buf[:]) == want
	case h.Mode == 0444 && name == "etc/nvidia/nvidia-application-profiles-rc.d/10-container.conf":
		return gpuApplicationProfile(src, h.Size, sourceGPUs)
	default:
		return false
	}
}

// NVIDIA's CDI hook writes a uint64 mask with one bit per GPU device minor.
// Minor numbers vary independently of the display index. Only the mask may
// vary, and its bit count must match the verified source device requests.
func gpuApplicationProfile(src io.Reader, size int64, sourceGPUs int) bool {
	const prefix = `{"profiles":[{"name":"_container_","settings":["EGLVisibleDGPUDevices",0x`
	const suffix = `]}],"rules":[{"pattern":[],"profile":"_container_"}]}`
	const fixed = int64(len(prefix) + len(suffix))
	if sourceGPUs <= 0 || size < fixed+1 || size > fixed+16 {
		return false
	}
	buf := make([]byte, size)
	if _, err := io.ReadFull(src, buf); err != nil {
		return false
	}
	body := string(buf)
	if !strings.HasPrefix(body, prefix) || !strings.HasSuffix(body, suffix) {
		return false
	}
	digits := body[len(prefix) : len(body)-len(suffix)]
	mask, err := strconv.ParseUint(digits, 16, 64)
	return err == nil && strconv.FormatUint(mask, 16) == digits && bits.OnesCount64(mask) == sourceGPUs
}

type layerEntry struct {
	Kind         byte
	Mode         int64
	Link, Digest string
}

func switchLayerChanges(changes []container.FilesystemChange) (map[string]container.ChangeType, error) {
	pending := make(map[string]container.ChangeType, len(changes))
	for _, d := range changes {
		name := strings.TrimPrefix(d.Path, "/")
		if name == "" || path.Clean(name) != name || path.IsAbs(name) || name == "." || name == ".." || strings.HasPrefix(name, "../") ||
			d.Kind != container.ChangeAdd && d.Kind != container.ChangeModify {
			return nil, errSwitchLayer
		}
		if name == "data" || name == "datasets" || strings.HasPrefix(name, "data/") || strings.HasPrefix(name, "datasets/") {
			continue
		}
		pending[name] = d.Kind
	}
	return pending, nil
}

// Compare content and permissions independent of archive order and timestamps.
func streamSwitchLayer(ctx context.Context, src io.Reader, dst io.Writer, changes []container.FilesystemChange, uid int, manifest map[string]layerEntry, sourceGPUs int) error {
	pending, err := switchLayerChanges(changes)
	if err != nil {
		return err
	}
	return filterSwitchLayer(ctx, src, dst, pending, uid, manifest, sourceGPUs)
}

func filterSwitchLayer(ctx context.Context, src io.Reader, dst io.Writer, pending map[string]container.ChangeType, uid int, manifest map[string]layerEntry, sourceGPUs int) error {
	progress, _ := ctx.Value(switchTrackerKey{}).(*switchTracker)
	tr, tw := tar.NewReader(progress.scan(src, len(pending))), tar.NewWriter(dst)
	for len(pending) > 0 {
		h, err := tr.Next()
		if err != nil {
			return errSwitchLayer
		}
		name := strings.TrimSuffix(strings.TrimPrefix(h.Name, "./"), "/")
		kind, changed := pending[name]
		if !changed {
			continue
		}
		delete(pending, name)
		if sourceGPUs > 0 && (gpuRuntimeArtifact(name, h, kind) || gpuRuntimeConfig(name, h, kind, tr, sourceGPUs)) {
			progress.processed()
			continue
		}
		if h.Uid == 0 && (h.Typeflag == tar.TypeDir || name == "usr/sbin/docker-init" && h.Typeflag == tar.TypeReg) {
			progress.processed()
			continue
		}
		if h.Uid != uid || h.Gid != uid || h.Mode&07000 != 0 || len(h.Xattrs) > 0 {
			return errSwitchLayer
		}
		entry := &tar.Header{Name: name, Typeflag: h.Typeflag, Mode: h.Mode & 0777, Uid: uid, Gid: uid, ModTime: h.ModTime}
		switch h.Typeflag {
		case tar.TypeReg:
			entry.Size = h.Size
		case tar.TypeDir:
		case tar.TypeSymlink:
			target := path.Join(path.Dir(name), h.Linkname)
			if path.IsAbs(h.Linkname) {
				// Python virtual environments normally link to the base interpreter.
				target = strings.TrimPrefix(path.Clean(h.Linkname), "/")
			}
			if target == ".." || strings.HasPrefix(target, "../") || target == "data" || target == "datasets" || strings.HasPrefix(target, "data/") || strings.HasPrefix(target, "datasets/") {
				return errSwitchLayer
			}
			entry.Linkname = h.Linkname
		default:
			return errSwitchLayer
		}
		if manifest == nil {
			// Preflight validates the same metadata without hashing or copying
			// the live filesystem. Next skips the rest of this entry.
			progress.processed()
			continue
		}
		if err := tw.WriteHeader(entry); err != nil {
			return err
		}
		digest := sha256.New()
		if _, err := io.Copy(io.MultiWriter(tw, digest), tr); err != nil {
			return err
		}
		manifest[name] = layerEntry{entry.Typeflag, entry.Mode, entry.Linkname, string(digest.Sum(nil))}
		progress.processed()
	}
	return tw.Close()
}

// Docker export excludes bind mounts. Always inspect the writable layer
// again after stopping: it can change while the application is still live.
func preflightSwitchLayer(ctx context.Context, cli *engine.Client, id string, uid, sourceGPUs int) error {
	switchStage(ctx, "preflight")
	diff, err := cli.ContainerDiff(ctx, id, client.ContainerDiffOptions{})
	if err != nil {
		return errors.New("无法读取系统盘变更，原实例未停机，请稍后重试")
	}
	pending, err := switchLayerChanges(diff.Changes)
	if err != nil {
		return errors.New("系统盘存在无法迁移的删除或路径变更，原实例未停机")
	}
	if len(pending) == 0 {
		return nil
	}
	src, err := cli.ContainerExport(ctx, id, client.ContainerExportOptions{})
	if err != nil {
		return errors.New("无法预检系统盘，原实例未停机，请稍后重试")
	}
	defer src.Close()
	err = filterSwitchLayer(ctx, src, io.Discard, pending, uid, nil, sourceGPUs)
	if ctx.Err() != nil {
		return errors.New("系统盘预检超时或已取消，原实例未停机，请重新检查资源")
	}
	if err != nil {
		return errors.New("系统盘预检未通过，原实例未停机。请核对特殊文件和权限变更，或联系管理员")
	}
	return nil
}

func transferSwitchLayer(ctx context.Context, cli *engine.Client, old, next string, uid, sourceGPUs int) error {
	switchStage(ctx, "copying")
	diff, err := cli.ContainerDiff(ctx, old, client.ContainerDiffOptions{})
	changes := diff.Changes
	if err != nil {
		return errSwitchLayer
	}
	if len(changes) == 0 {
		return nil
	}
	src, err := cli.ContainerExport(ctx, old, client.ContainerExportOptions{})
	if err != nil {
		return errSwitchLayer
	}
	defer src.Close()
	reader, writer := io.Pipe()
	expected := make(map[string]layerEntry)
	done := make(chan error, 1)
	go func() {
		e := streamSwitchLayer(ctx, src, writer, changes, uid, expected, sourceGPUs)
		writer.CloseWithError(e)
		done <- e
	}()
	_, err = cli.CopyToContainer(ctx, next, client.CopyToContainerOptions{DestinationPath: "/", Content: reader, CopyUIDGID: true})
	reader.Close()
	src.Close()
	if e := <-done; e != nil {
		return errSwitchLayer
	}
	if err != nil {
		return errors.New("系统盘写入失败，已保留原环境，请检查可用空间")
	}
	if len(expected) == 0 {
		return nil
	}
	switchStage(ctx, "verifying")
	verify, err := cli.ContainerExport(ctx, next, client.ContainerExportOptions{})
	if err != nil {
		return errSwitchLayer
	}
	defer verify.Close()
	actual := make(map[string]layerEntry)
	// A created container can lack Docker-generated files from the last run.
	replayed := make([]container.FilesystemChange, 0, len(expected))
	for name := range expected {
		replayed = append(replayed, container.FilesystemChange{Path: "/" + name, Kind: container.ChangeAdd})
	}
	if err := streamSwitchLayer(ctx, verify, io.Discard, replayed, uid, actual, 0); err != nil || !maps.Equal(expected, actual) {
		return errors.New("系统盘文件或权限校验失败，已保留原环境")
	}
	return nil
}
