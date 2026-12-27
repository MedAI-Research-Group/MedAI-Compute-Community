package instance

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"maps"
	"path"
	"regexp"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

var errSwitchLayer = errors.New("系统盘包含无法安全迁移的删除、特殊文件或权限变更，已保留原环境")

// Filter the stopped filesystem against Docker's writable-layer diff. No
// archive is extracted on the host, and bind mounts are never replayed.
func copySwitchLayer(src io.Reader, dst io.Writer, changes []container.FilesystemChange, uid int) error {
	return streamSwitchLayer(src, dst, changes, uid, make(map[string]layerEntry), false)
}

var (
	driverLibrary  = regexp.MustCompile(`^(libcuda|libcudadebugger|libnvidia-(cfg|ml|nvvm|opencl|pkcs11(-openssl3)?|ptxjitcompiler|tileiras))\.so(\.[0-9]+)*$`)
	driverFirmware = regexp.MustCompile(`^usr/lib/firmware/nvidia/[0-9]+(\.[0-9]+)+/gsp_[a-z0-9]+\.bin$`)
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
	case "usr/bin/nvidia-smi", "usr/bin/nvidia-debugdump", "usr/bin/nvidia-persistenced", "usr/bin/nvidia-cuda-mps-control", "usr/bin/nvidia-cuda-mps-server":
		return h.Typeflag == tar.TypeReg && h.Mode == 0755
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

type layerEntry struct {
	Kind         byte
	Mode         int64
	Link, Digest string
}

// Compare content and permissions independent of archive order and timestamps.
func streamSwitchLayer(src io.Reader, dst io.Writer, changes []container.FilesystemChange, uid int, manifest map[string]layerEntry, gpuSource bool) error {
	pending := make(map[string]container.ChangeType, len(changes))
	for _, d := range changes {
		name := strings.TrimPrefix(d.Path, "/")
		if name == "" || path.Clean(name) != name || path.IsAbs(name) || name == "." || name == ".." || strings.HasPrefix(name, "../") ||
			d.Kind != container.ChangeAdd && d.Kind != container.ChangeModify {
			return errSwitchLayer
		}
		if name == "data" || name == "datasets" || strings.HasPrefix(name, "data/") || strings.HasPrefix(name, "datasets/") {
			continue
		}
		pending[name] = d.Kind
	}
	tr, tw := tar.NewReader(src), tar.NewWriter(dst)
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
		if gpuSource && gpuRuntimeArtifact(name, h, kind) {
			continue
		}
		if h.Uid == 0 && (h.Typeflag == tar.TypeDir || name == "usr/sbin/docker-init" && h.Typeflag == tar.TypeReg) {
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
		if err := tw.WriteHeader(entry); err != nil {
			return err
		}
		digest := sha256.New()
		if _, err := io.Copy(io.MultiWriter(tw, digest), tr); err != nil {
			return err
		}
		manifest[name] = layerEntry{entry.Typeflag, entry.Mode, entry.Linkname, string(digest.Sum(nil))}
	}
	return tw.Close()
}

func transferSwitchLayer(ctx context.Context, cli *engine.Client, old, next string, uid int, gpuSource bool) error {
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
		e := streamSwitchLayer(src, writer, changes, uid, expected, gpuSource)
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
	if err := streamSwitchLayer(verify, io.Discard, replayed, uid, actual, false); err != nil || !maps.Equal(expected, actual) {
		return errors.New("系统盘文件或权限校验失败，已保留原环境")
	}
	return nil
}
