package instance

import (
	"archive/tar"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

type Snapshot struct {
	ID       string    `json:"id"`
	ImageID  int64     `json:"imageId"`
	Digest   string    `json:"digest"`
	Checksum string    `json:"checksum"`
	Source   string    `json:"source"`
	Created  time.Time `json:"created"`
	Bytes    int64     `json:"bytes"`
}

var ErrSnapshotUnsupported = errors.New("环境快照不支持删除镜像文件、范围外的个人文件、链接、特殊文件或权限变更，请另做备份")
var errSnapshot = errors.New("环境快照不可用，请刷新并核对原镜像")
var snapshotLocks [64]sync.Mutex

// Only the service can reach this directory. It is never registered or mounted
// as a workspace. The account UUID prevents reuse after account replacement.
func snapshotRoot(ctx context.Context, owner uint, write bool) (string, error) {
	db := global.GVA_DB.WithContext(ctx)
	identity, err := runtimeIdentity(db, owner)
	if err != nil {
		return "", err
	}
	root := configuredWorkspaceRoot()
	if root == "" {
		return "", ErrStorageQuota
	}
	dir := filepath.Join(root, fmt.Sprintf(".snapshots-%d-%s", owner, identity.AccountUUID))
	if overlapsDatasetStorage(dir) {
		return "", ErrStorageQuota
	}
	if write {
		if !quotaEnabled() {
			return "", ErrStorageQuota
		}
		err = os.Mkdir(dir, 0700)
		if err != nil && !os.IsExist(err) {
			return "", err
		}
		fresh := err == nil
		scope, err := filemanager.OpenWorkspace(dir)
		if err != nil {
			return "", ErrStorageQuota
		}
		defer scope.Close()
		if err = PrepareStorageWrite(ctx, scope, "workspace", owner, fresh); err != nil {
			if fresh {
				_ = os.Remove(dir)
			}
			return "", err
		}
		limit, used, err := scope.ProjectQuota(projectID("workspace", owner), 0)
		if err != nil || limit <= 0 {
			return "", ErrStorageQuota
		}
		if used >= uint64(limit)<<30 {
			return "", syscall.EDQUOT
		}
	}
	return dir, nil
}

func snapshotInfo(dir, id string) (Snapshot, error) {
	var s Snapshot
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		return s, errSnapshot
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return s, errSnapshot
	}
	defer root.Close()
	entry, err := root.Lstat(id)
	if err != nil || !entry.IsDir() {
		return s, errSnapshot
	}
	raw, err := root.ReadFile(filepath.Join(id, "info.json"))
	if err != nil || json.Unmarshal(raw, &s) != nil || s.ID != id || s.Digest == "" {
		return s, errSnapshot
	}
	return s, nil
}

func Snapshots(ctx context.Context, owner uint, remove string) ([]Snapshot, error) {
	lock := &snapshotLocks[owner%uint(len(snapshotLocks))]
	lock.Lock()
	defer lock.Unlock()
	dir, err := snapshotRoot(ctx, owner, false)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		if os.IsNotExist(err) && remove == "" {
			return []Snapshot{}, nil
		}
		return nil, err
	}
	defer root.Close()
	if remove != "" {
		if _, err = snapshotInfo(dir, remove); err != nil {
			return nil, err
		}
		if err = root.RemoveAll(remove); err != nil {
			return nil, err
		}
	}
	list := []Snapshot{}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return list, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".pending-") {
			if err = root.RemoveAll(entry.Name()); err != nil {
				return nil, err
			}
			continue
		}
		s, err := snapshotInfo(dir, entry.Name())
		if err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	return list, nil
}

type restoration struct {
	Snapshot
	layer *os.File
}

func openSnapshot(ctx context.Context, owner uint, id string, imageID int64) (*restoration, error) {
	lock := &snapshotLocks[owner%uint(len(snapshotLocks))]
	lock.Lock()
	defer lock.Unlock()
	dir, err := snapshotRoot(ctx, owner, false)
	if err != nil {
		return nil, err
	}
	s, err := snapshotInfo(dir, id)
	if err != nil || s.ImageID != imageID {
		return nil, errSnapshot
	}
	if _, err = snapshotRoot(ctx, owner, true); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errSnapshot
	}
	defer root.Close()
	layer, err := root.Open(filepath.Join(id, "layer.tar"))
	if err != nil {
		return nil, errSnapshot
	}
	if info, err := layer.Stat(); err != nil || info.Size() != s.Bytes {
		layer.Close()
		return nil, errSnapshot
	}
	hash := sha256.New()
	if _, err = io.Copy(hash, layer); err != nil || fmt.Sprintf("%x", hash.Sum(nil)) != s.Checksum {
		layer.Close()
		return nil, errSnapshot
	}
	if _, err = layer.Seek(0, io.SeekStart); err != nil {
		layer.Close()
		return nil, errSnapshot
	}
	return &restoration{s, layer}, nil
}

func SaveSnapshot(ctx context.Context, owner uint, inst model.Instance) (Snapshot, error) {
	lock := &snapshotLocks[owner%uint(len(snapshotLocks))]
	lock.Lock()
	defer lock.Unlock()
	var s Snapshot
	dir, err := snapshotRoot(ctx, owner, true)
	if err != nil {
		return s, err
	}
	tmp, err := os.MkdirTemp(dir, ".pending-")
	if err != nil {
		return s, err
	}
	defer os.RemoveAll(tmp)
	file, err := os.OpenFile(filepath.Join(tmp, "layer.tar"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return s, err
	}
	hash := sha256.New()
	layer := tar.NewWriter(io.MultiWriter(file, hash))
	digest, err := readEnvironment(ctx, inst, layer, nil)
	if err == nil {
		err = layer.Close()
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return s, err
	}
	info, err := os.Stat(file.Name())
	if err != nil {
		return s, err
	}
	s = Snapshot{ID: uuid.NewString(), ImageID: value(inst.ImageId), Digest: digest, Checksum: fmt.Sprintf("%x", hash.Sum(nil)), Source: value(inst.Name), Created: time.Now().UTC(), Bytes: info.Size()}
	metadata, err := json.Marshal(s)
	if err != nil {
		return s, err
	}
	manifest, err := os.OpenFile(filepath.Join(tmp, "info.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return s, err
	}
	if _, err = manifest.Write(metadata); err == nil {
		err = manifest.Sync()
	}
	if closeErr := manifest.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return s, err
	}
	if err = ctx.Err(); err != nil {
		return s, err
	}
	return s, os.Rename(tmp, filepath.Join(dir, s.ID))
}

var packageName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,199}$")
var packageVersion = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.!+-]{0,199}$")

// Read distribution headers without running the member's shell or pip, including
// on stopped containers. Never emit URLs, arbitrary metadata or index credentials.
func Dependencies(ctx context.Context, inst model.Instance) (string, error) {
	packages := map[string]bool{}
	digest, err := readEnvironment(ctx, inst, nil, packages)
	if err != nil {
		return "", err
	}
	lines := make([]string, 0, len(packages))
	for item := range packages {
		lines = append(lines, item)
	}
	sort.Strings(lines)
	return "# Docker image " + digest + "\n# Python distributions outside mounted directories\n" + strings.Join(lines, "\n") + "\n", nil
}

func addPackage(r io.Reader, packages map[string]bool) error {
	scanner := bufio.NewScanner(io.LimitReader(r, 64<<10))
	var name, version string
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			break
		}
		if strings.HasPrefix(line, "Name: ") {
			name = strings.TrimSpace(line[6:])
		}
		if strings.HasPrefix(line, "Version: ") {
			version = strings.TrimSpace(line[9:])
		}
		if name != "" && version != "" {
			break
		}
	}
	if packageName.MatchString(name) && packageVersion.MatchString(version) {
		packages[name+"=="+version] = true
		if len(packages) > 50000 {
			return errSnapshot
		}
	}
	return scanner.Err()
}

func credentialPath(name string) bool {
	for _, part := range strings.Split(name, "/") {
		switch strings.ToLower(part) {
		case ".ssh", ".aws", ".kube", ".docker", ".netrc", ".pypirc", ".env", "credentials", "authorized_keys", "id_rsa", "id_ed25519", ".git-credentials":
			return true
		}
	}
	return false
}

// Mount roots belong to persistent storage and must stay out of exported layers.
func mountedStoragePath(name string) bool {
	root, _, _ := strings.Cut(name, "/")
	return root == "data" || root == "datasets" || root == "models"
}

// Docker export reads the container filesystem without bind mounts or Docker
// configuration. Only re-encode changed member files, never extract on the host.
func readEnvironment(ctx context.Context, inst model.Instance, layer *tar.Writer, packages map[string]bool) (string, error) {
	node, err := containerNode(ctx, &inst)
	id := value(inst.ContainerId)
	if err != nil || value(node.DockerAddress) != localDockerAddress || id == "" || value(inst.ImageId) <= 0 {
		return "", errSnapshot
	}
	cli, err := localDiskClient()
	if err != nil {
		return "", err
	}
	defer cli.Close()
	details, err := cli.Inspect(ctx, id)
	if err != nil || !probeImageID.MatchString(details.Image) {
		return "", errSnapshot
	}
	if _, err = PersonalRuntimeUser(ctx, &inst, details); err != nil {
		return "", err
	}
	changed := map[string]bool{}
	if layer != nil {
		diff, err := cli.ContainerDiff(ctx, id, client.ContainerDiffOptions{})
		if err != nil {
			return "", err
		}
		for _, d := range diff.Changes {
			name := strings.TrimPrefix(d.Path, "/")
			if mountedStoragePath(name) || credentialPath(name) {
				continue
			}
			// Docker archive upload cannot replay whiteouts safely.
			if (d.Kind != container.ChangeAdd && d.Kind != container.ChangeModify) || !filepath.IsLocal(name) || path.Clean(name) != name {
				return "", ErrSnapshotUnsupported
			}
			changed[name] = true
		}
	}
	stream, err := cli.ContainerExport(ctx, id, client.ContainerExportOptions{})
	if err != nil {
		return "", err
	}
	defer stream.Close()
	tr := tar.NewReader(stream)
	uid := runtimeIDBase + int(value(inst.UserId))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		name := strings.TrimSuffix(strings.TrimPrefix(h.Name, "./"), "/")
		if !filepath.IsLocal(name) || path.Clean(name) != name || mountedStoragePath(name) {
			continue
		}
		if packages != nil {
			if h.Typeflag == tar.TypeReg && strings.HasSuffix(name, ".dist-info/METADATA") {
				if err = addPackage(tr, packages); err != nil {
					return "", err
				}
			}
			continue
		}
		if !changed[name] {
			continue
		}
		delete(changed, name)
		// With --init, Docker may export the root-owned mount point for its
		// init binary. The daemon supplies it again when the new instance starts.
		if name == "usr/sbin/docker-init" && details.HostConfig != nil && value(details.HostConfig.Init) &&
			h.Typeflag == tar.TypeReg && h.Uid == 0 && h.Gid == 0 {
			continue
		}
		// Docker also reports parent directories when their children change.
		if h.Typeflag == tar.TypeDir && h.Uid != uid {
			continue
		}
		if h.Uid != uid || h.Gid != uid || h.Mode&07000 != 0 ||
			(!strings.HasPrefix(name, "tmp/") && !strings.HasPrefix(name, "var/tmp/") && !strings.HasPrefix(name, "opt/") && !strings.HasPrefix(name, "usr/local/")) {
			return "", ErrSnapshotUnsupported
		}
		entry := &tar.Header{Name: name, Typeflag: h.Typeflag, Mode: h.Mode & 0777, Uid: uid, Gid: uid, ModTime: h.ModTime}
		switch h.Typeflag {
		case tar.TypeReg:
			entry.Size = h.Size
		case tar.TypeDir:
		default:
			return "", ErrSnapshotUnsupported
		}
		if err = layer.WriteHeader(entry); err != nil {
			return "", err
		}
		if _, err = io.Copy(layer, tr); err != nil {
			return "", err
		}
	}
	if _, err = io.Copy(io.Discard, stream); err != nil {
		return "", err
	}
	if len(changed) != 0 {
		return "", ErrSnapshotUnsupported
	}
	return details.Image, ctx.Err()
}
