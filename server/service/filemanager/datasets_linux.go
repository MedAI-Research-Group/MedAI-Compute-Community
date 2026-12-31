package filemanager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"golang.org/x/sys/unix"
)

const (
	maxDatasetTreeDepth     = 3
	maxDatasetSubdirsPerDir = 100
	maxDatasetTreeNodes     = 500
	maxDatasetEntriesRead   = 1024
	datasetTreeTimeout      = 5 * time.Second
	datasetCollections      = ".medai-dataset-collections"
)

func DatasetRoot() string {
	if root := os.Getenv("EVAL_DATASETS_ROOT"); root != "" {
		return filepath.Clean(root)
	}
	return "/data/datasets"
}

func datasetCollectionPath(visibility instance.DatasetVisibility, ownerID uint) (string, error) {
	switch visibility {
	case instance.DatasetLegacy:
		return ".", nil
	case instance.DatasetPublic:
		return path.Join(datasetCollections, "public"), nil
	case instance.DatasetPrivate:
		if ownerID != 0 {
			return path.Join(datasetCollections, "private", strconv.FormatUint(uint64(ownerID), 10)), nil
		}
	}
	return "", ErrPath
}

func OpenDatasets(visibility instance.DatasetVisibility, ownerID uint, create bool) (*Scope, error) {
	return OpenDatasetStorage(visibility, ownerID, create, "hdd")
}

func OpenDatasetStorage(visibility instance.DatasetVisibility, ownerID uint, create bool, storage string) (*Scope, error) {
	collection, err := datasetCollectionPath(visibility, ownerID)
	if err != nil {
		return nil, err
	}
	root := DatasetRoot()
	if storage == "ssd" {
		if visibility == instance.DatasetLegacy || !SSDReady() {
			return nil, ErrRestricted
		}
		root = SSDRoot
	} else if storage != "" && storage != "hdd" {
		return nil, ErrRestricted
	}
	if !filepath.IsAbs(root) || root == "/" {
		return nil, ErrPath
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	if resolved != root {
		return nil, ErrSymlink
	}
	scope, err := OpenWorkspace(root)
	if err != nil {
		return nil, err
	}
	scope.datasetPath = root
	if collection == "." {
		return scope, nil
	}
	defer scope.Close()
	handle, err := scope.openPinned(".")
	if err != nil {
		return nil, err
	}
	current := "."
	for _, name := range strings.Split(collection, "/") {
		if create {
			err = unix.Mkdirat(int(handle.Fd()), name, 0700)
			if err != nil && !errors.Is(err, fs.ErrExist) {
				handle.Close()
				return nil, err
			}
		}
		handle.Close()
		current = path.Join(current, name)
		handle, err = scope.openPinned(current)
		if err != nil {
			return nil, err
		}
		var stat unix.Stat_t
		if err := unix.Fstat(int(handle.Fd()), &stat); err != nil {
			handle.Close()
			return nil, err
		}
		if stat.Mode&unix.S_IFMT != unix.S_IFDIR || stat.Uid != uint32(os.Geteuid()) || stat.Mode&0077 != 0 {
			handle.Close()
			return nil, ErrRestricted
		}
	}
	collectionRoot, err := os.OpenRoot(fdPath(handle))
	if err != nil {
		handle.Close()
		return nil, err
	}
	return &Scope{
		root: collectionRoot, workspaceHandle: handle,
		datasetPath: filepath.Join(root, filepath.FromSlash(collection)),
	}, nil
}

type DatasetDirectory struct {
	Name       string             `json:"name"`
	Path       string             `json:"path"`
	EntryCount int                `json:"entryCount"`
	Truncated  bool               `json:"truncated,omitempty"`
	Children   []DatasetDirectory `json:"children"`
}

type DatasetFolder struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type DatasetFolderPage struct {
	Path       string          `json:"path"`
	Parent     string          `json:"parent"`
	Folders    []DatasetFolder `json:"folders"`
	NextOffset *int            `json:"nextOffset"`
}

// BrowseDatasetFolders reads one folder at a time without descending into its children.
func (scope *Scope) BrowseDatasetFolders(ctx context.Context, name, search string, offset int) (DatasetFolderPage, error) {
	ctx, cancel := context.WithTimeout(ctx, datasetTreeTimeout)
	defer cancel()
	name, err := scope.normalize(name)
	if err != nil || offset < 0 || scope.allowed(name) != nil {
		return DatasetFolderPage{}, ErrPath
	}
	pinned, err := scope.openPinned(name)
	if err != nil {
		return DatasetFolderPage{}, err
	}
	defer pinned.Close()
	dir, err := os.OpenFile(fdPath(pinned), os.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return DatasetFolderPage{}, err
	}
	defer dir.Close()
	page := DatasetFolderPage{
		Path: scope.external(name), Parent: scope.external(path.Dir(name)), Folders: []DatasetFolder{},
	}
	for skipped := 0; skipped < offset; {
		if err := ctx.Err(); err != nil {
			return DatasetFolderPage{}, err
		}
		rows, err := dir.ReadDir(min(256, offset-skipped))
		if errors.Is(err, io.EOF) {
			return page, nil
		}
		if err != nil {
			return DatasetFolderPage{}, err
		}
		skipped += len(rows)
	}
	search = strings.ToLower(strings.TrimSpace(search))
	next := offset
	for next-offset < maxDatasetEntriesRead {
		if err := ctx.Err(); err != nil {
			return DatasetFolderPage{}, err
		}
		batch := min(128, maxDatasetEntriesRead-(next-offset))
		rows, err := dir.ReadDir(batch)
		if err != nil && !errors.Is(err, io.EOF) {
			return DatasetFolderPage{}, err
		}
		for index, row := range rows {
			next++
			rel := path.Join(name, row.Name())
			if !row.IsDir() || scope.allowed(rel) != nil || drivePath(row.Name()) ||
				strings.Contains(row.Name(), "\\") || !strings.Contains(strings.ToLower(row.Name()), search) {
				continue
			}
			if unix.Faccessat(int(pinned.Fd()), row.Name(), unix.R_OK|unix.X_OK, unix.AT_EACCESS|unix.AT_SYMLINK_NOFOLLOW) != nil {
				continue
			}
			page.Folders = append(page.Folders, DatasetFolder{Name: row.Name(), Path: rel})
			if len(page.Folders) == maxDatasetSubdirsPerDir {
				if index < len(rows)-1 || err == nil {
					page.NextOffset = &next
				}
				return page, nil
			}
		}
		if errors.Is(err, io.EOF) {
			return page, nil
		}
	}
	page.NextOffset = &next
	return page, nil
}

func (scope *Scope) DatasetTree(ctx context.Context) ([]DatasetDirectory, error) {
	ctx, cancel := context.WithTimeout(ctx, datasetTreeTimeout)
	defer cancel()
	budget := maxDatasetTreeNodes
	root, err := scope.scanDatasets(ctx, ".", 0, &budget)
	return root.Children, err
}

func (s *Scope) scanDatasets(ctx context.Context, name string, depth int, budget *int) (DatasetDirectory, error) {
	node := DatasetDirectory{Name: path.Base(name), Path: name, Children: []DatasetDirectory{}}
	pinned, err := s.openPinned(name)
	if err != nil {
		return node, err
	}
	dir, err := os.OpenFile(fdPath(pinned), os.O_RDONLY|unix.O_DIRECTORY, 0)
	pinned.Close()
	if err != nil {
		return node, err
	}
	defer dir.Close()
	var subdirs []string
	entriesSeen := 0
	for {
		if err := ctx.Err(); err != nil {
			return node, err
		}
		batch := min(256, maxDatasetEntriesRead+1-entriesSeen)
		entries, err := dir.ReadDir(batch)
		if err != nil && !errors.Is(err, io.EOF) {
			return node, err
		}
		for _, entry := range entries {
			entriesSeen++
			if entriesSeen > maxDatasetEntriesRead {
				node.Truncated = true
				break
			}
			rel := path.Join(name, entry.Name())
			if s.allowed(rel) != nil || drivePath(entry.Name()) || strings.Contains(entry.Name(), "\\") {
				continue
			}
			switch {
			case entry.IsDir():
				subdirs = append(subdirs, rel)
			case entry.Type().IsRegular():
				node.EntryCount++
			}
		}
		if node.Truncated || errors.Is(err, io.EOF) {
			break
		}
	}
	slices.Sort(subdirs)
	if len(subdirs) == 0 {
		return node, nil
	}
	if depth >= maxDatasetTreeDepth || (depth > 0 && len(subdirs) > maxDatasetSubdirsPerDir) {
		node.EntryCount += len(subdirs)
		node.Truncated = true
		return node, nil
	}
	for idx, rel := range subdirs {
		if *budget <= 0 || len(node.Children) >= maxDatasetSubdirsPerDir {
			node.EntryCount += len(subdirs) - idx
			node.Truncated = true
			break
		}
		*budget--
		child, err := s.scanDatasets(ctx, rel, depth+1, budget)
		if errors.Is(err, ErrSymlink) || errors.Is(err, fs.ErrNotExist) ||
			errors.Is(err, fs.ErrPermission) || errors.Is(err, unix.ENOTDIR) {
			*budget++
			continue
		}
		if err != nil {
			return node, err
		}
		node.Children = append(node.Children, child)
		node.EntryCount++
	}
	return node, nil
}

func splitDatasetReference(reference string) (instance.DatasetVisibility, string) {
	category, name, found := strings.Cut(reference, ":")
	visibility := instance.DatasetVisibility(category)
	if found && (visibility == instance.DatasetPublic || visibility == instance.DatasetPrivate) {
		return visibility, name
	}
	return instance.DatasetLegacy, reference
}

// WithDatasetDirectories holds off file-manager renames and deletions until
// Docker has opened the validated host paths.
func WithDatasetDirectories(ownerID uint, allowLegacy bool, names []string, use func([]instance.DatasetMount) error) error {
	return WithStoredDatasetDirectories(ownerID, allowLegacy, names, nil, use)
}

// WithStoredDatasetDirectories preserves pre-version directories literally named
// @v/123. Only an existing, unversioned binding can select that interpretation.
// The caller still compares every resolved source and target with Docker.
func WithStoredDatasetDirectories(ownerID uint, allowLegacy bool, names []string, stored []instance.DatasetMount, use func([]instance.DatasetMount) error) error {
	if len(names) == 0 {
		return use(nil)
	}
	mutation.Lock()
	defer mutation.Unlock()

	unversioned := make(map[string]bool)
	storedSources := make(map[string]string)
	for _, m := range stored {
		storedSources[m.Reference] = m.Source
		if m.Version == "" {
			unversioned[m.Reference] = true
		}
	}
	type selection struct {
		visibility instance.DatasetVisibility
		name       string
	}
	scopes := make(map[string]*Scope)
	selected := make(map[selection]instance.DatasetMount, len(names))
	for i, raw := range names {
		visibility, name := splitDatasetReference(raw)
		// Stored bindings may be checked by another account's administrator.
		// Identify private or malformed inputs by position only.
		fail := func(reason string) error {
			if len(stored) == 0 {
				return errors.New(reason)
			}
			if _, ok := instance.DatasetVersionID(raw); ok && visibility == instance.DatasetPublic && !unversioned[raw] {
				return fmt.Errorf("%s，请核对数据集 %s", reason, raw)
			}
			return fmt.Errorf("%s，请核对第 %d 个数据集绑定", reason, i+1)
		}
		if !allowLegacy && visibility == instance.DatasetLegacy {
			return fail("没有访问旧数据集的权限")
		}
		var version instance.DatasetVersion
		if visibility != instance.DatasetLegacy && strings.HasPrefix(name, "@v/") && !unversioned[raw] {
			id, ok := instance.DatasetVersionID(raw)
			expectedOwner := ownerID
			if visibility == instance.DatasetPublic {
				expectedOwner = 0
			}
			if !ok || ownerID == 0 || global.GVA_DB.Omit("Manifest").Where("id = ? AND visibility = ? AND owner_id = ?", id, visibility, expectedOwner).First(&version).Error != nil ||
				version.DatasetID == 0 || version.Number == 0 || version.Reference() != raw || version.StorageMove != "" {
				return fail("数据集版本不可用或正在移动")
			}
		}
		keyScope := string(visibility) + ":" + version.Storage
		scope := scopes[keyScope]
		if scope == nil {
			var err error
			scope, err = OpenDatasetStorage(visibility, ownerID, false, version.Storage)
			if err != nil {
				return fail("无法打开所选数据集库")
			}
			defer scope.Close()
			scopes[keyScope] = scope
		}
		normalized, err := scope.normalize(name)
		if err != nil || normalized == "." || scope.allowed(normalized) != nil {
			return fail("数据集路径无效")
		}
		var projection *instance.DatasetVersion
		if visibility != instance.DatasetLegacy && strings.HasPrefix(normalized, "@v/") && !unversioned[raw] {
			if version.ID == 0 {
				return fail("数据集版本不可用")
			}
			normalized = DatasetVersionDirectory(version.ID)
			if version.InPlacePath != "" {
				normalized, err = scope.registeredName(version)
				if err != nil {
					return fail("原地登记的数据集不可用")
				}
			}
		} else if visibility == instance.DatasetPublic && os.Getenv("MEDAI_DATASET_SSD") == "1" {
			top, _, _ := strings.Cut(normalized, "/")
			var moved []instance.DatasetVersion
			if global.GVA_DB.Select("id", "visibility", "owner_id", "in_place_path", "storage", "storage_move").
				Where("in_place_path = ? AND (storage_move <> '' OR storage = 'ssd')", top).Limit(2).Find(&moved).Error != nil {
				return fail("请从资源库按版本挂载数据集")
			}
			if len(moved) > 0 {
				if len(moved) != 1 || !unversioned[raw] || raw != "public:"+top || storedSources[raw] != filepath.Join(scope.datasetPath, top) {
					return fail("请从资源库按版本挂载数据集")
				}
				projection = &moved[0]
			}
		}
		name = normalized
		key := selection{visibility, name}
		if _, exists := selected[key]; exists {
			continue
		}
		var dir *os.File
		if projection != nil {
			dir, err = scope.storedPublicProjection(*projection)
			if err != nil {
				return fail("原有数据集只读挂载与 SSD 版本不一致")
			}
		} else {
			dir, err = scope.openPinned(name)
			if err != nil {
				return fail("数据集目录不可访问")
			}
		}
		info, err := dir.Stat()
		readable := canAccess(dir, unix.R_OK|unix.X_OK)
		dir.Close()
		if err != nil || !info.IsDir() || !readable {
			return fail("数据集目录不可访问")
		}
		reference, target := name, "/datasets/"+name
		var label string
		if version.ID != 0 {
			reference, target, label = version.Reference(), version.Target(), fmt.Sprintf("v%d", version.Number)
		} else if visibility != instance.DatasetLegacy {
			reference = string(visibility) + ":" + name
			target = "/datasets/" + string(visibility) + "/" + name
		} else if prefix, _ := splitDatasetReference(name); prefix != instance.DatasetLegacy {
			// Preserve a legacy directory whose literal name starts with a new prefix.
			reference = "./" + name
		}
		source := filepath.Join(scope.datasetPath, filepath.FromSlash(name))
		if visibility == instance.DatasetPrivate && version.ID != 0 && version.FileCount > 0 {
			if stored == nil {
				var manifest instance.DatasetVersion
				if err := global.GVA_DB.Select("manifest").First(&manifest, version.ID).Error; err != nil || len(manifest.Manifest) != version.FileCount {
					return fail("无法核实私有数据集清单")
				}
				files := make([]TransferFile, len(manifest.Manifest))
				for i, f := range manifest.Manifest {
					files[i] = TransferFile{Path: f.Path, Size: f.Size, SHA256: f.SHA256}
				}
				source, err = scope.PrepareLiveMount(context.Background(), name, version.ID, files)
				if err != nil {
					return fail("无法准备数据集自动同步目录，请检查私有存储配额")
				}
			} else if saved := storedSources[reference]; saved != source {
				if CheckLiveSource(source, saved, version.ID) != nil {
					return fail("数据集自动同步目录不可用")
				}
				source = saved
			}
		}
		selected[key] = instance.DatasetMount{
			Reference: reference, Visibility: visibility, Version: label,
			Source: source, Target: target,
		}
	}
	mounts := make([]instance.DatasetMount, 0, len(selected))
	targets := make(map[string]bool, len(selected))
	for key, mount := range selected {
		covered := false
		for parent := path.Dir(key.name); parent != "."; parent = path.Dir(parent) {
			if _, exists := selected[selection{key.visibility, parent}]; exists {
				covered = true
				break
			}
		}
		if !covered {
			if targets[mount.Target] {
				return fmt.Errorf("数据集的容器挂载路径重叠: %q", mount.Target)
			}
			targets[mount.Target] = true
			mounts = append(mounts, mount)
		}
	}
	for target := range targets {
		for parent := path.Dir(target); parent != "/datasets"; parent = path.Dir(parent) {
			if targets[parent] {
				return fmt.Errorf("数据集的容器挂载路径重叠: %q", target)
			}
		}
	}
	slices.SortFunc(mounts, func(a, b instance.DatasetMount) int { return strings.Compare(a.Reference, b.Reference) })
	return use(mounts)
}
