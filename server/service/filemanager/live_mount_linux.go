package filemanager

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

// Containers bind the files directory, never the metadata or the immutable
// catalog tree. Keep its inode stable across appends and controller restarts.
var liveMu sync.Mutex

func liveName(id uint) string { return ".live-" + versionName(id) }

func liveSource(source string, id uint) string {
	return path.Join(path.Dir(source), liveName(id), "files")
}

// Match only the derived path for the authenticated original binding. Old
// direct bindings keep their exact source and must not be silently redirected.
func CheckLiveSource(original, stored string, id uint) error {
	if id == 0 || stored != liveSource(original, id) {
		return ErrRestricted
	}
	return checkLiveDir(stored)
}

func checkLiveDir(dir string) error {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir {
		return ErrRestricted
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || !ModelReadable(dir, info) {
		return ErrRestricted
	}
	return nil
}

// PrepareLiveMount is called only after resolving a private catalog version.
// All instances starting at that version share a directory of read-only links.
func (s *Scope) PrepareLiveMount(ctx context.Context, base string, id uint, files []TransferFile) (string, error) {
	if id == 0 || len(files) == 0 || !s.privateVersion(base) {
		return "", ErrRestricted
	}
	liveMu.Lock()
	defer liveMu.Unlock()
	store, err := s.versionDirectory(path.Dir(base))
	if err != nil {
		return "", err
	}
	defer store.Close()
	name := liveName(id)
	source := path.Join(store.datasetPath, name, "files")
	if _, err = store.root.Lstat(name); err == nil {
		view, err := store.versionDirectory(name)
		if err != nil {
			return "", err
		}
		defer view.Close()
		return source, checkLiveDir(source)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}

	tmp := ".creating-" + versionName(id)
	if err = store.removeVersionTree(tmp); err != nil {
		return "", err
	}
	if err = store.root.Mkdir(tmp, 0700); err != nil {
		return "", err
	}
	defer store.removeVersionTree(tmp)
	view, err := store.versionDirectory(tmp)
	if err != nil {
		return "", err
	}
	defer view.Close()
	if err = view.root.Mkdir("files", 0700); err != nil {
		return "", err
	}
	if err = GrantModelRead(path.Join(view.datasetPath, "files"), true); err != nil {
		return "", err
	}
	if err = s.advanceView(ctx, view, base, []uint{id}, files); err != nil {
		return "", err
	}
	if err = store.root.Rename(tmp, name); err != nil {
		return "", err
	}
	return source, syncDir(store.root, ".")
}

func (s *Scope) privateVersion(dir string) bool {
	return (path.Dir(s.datasetPath) == path.Join(DatasetRoot(), datasetCollections, "private") ||
		path.Dir(s.datasetPath) == path.Join(SSDRoot, datasetCollections, "private") && path.Dir(dir) == versionStore) &&
		(s.checkTransferDestination(TransferSpec{Library: true, Destination: dir}) == nil ||
			strings.HasPrefix(dir, ".models/") && ValidModelDirectory(strings.TrimPrefix(dir, ".models/")))
}

// Sync only mounts following the approved base. A full upload starts a new
// lineage. The marker advances last, so retrying a delivery is idempotent.
func (s *Scope) SyncLiveMounts(ctx context.Context, dest string, base, next uint, files []TransferFile, mounts []instance.DatasetMount) error {
	if !s.privateVersion(dest) || base == 0 || next == 0 || base == next || len(files) == 0 {
		return ErrRestricted
	}
	liveMu.Lock()
	defer liveMu.Unlock()
	store, err := s.versionDirectory(path.Dir(dest))
	if err != nil {
		return err
	}
	defer store.Close()
	seen := map[uint]bool{}
	for _, m := range mounts {
		if m.Visibility != instance.DatasetPrivate {
			continue
		}
		id, ok := instance.DatasetVersionID(m.Reference)
		if path.Dir(dest) == ".models" {
			id, ok = instance.ModelVersionID(m.Reference)
		}
		if !ok || seen[id] || m.Source != path.Join(store.datasetPath, liveName(id), "files") {
			continue
		}
		seen[id] = true
		view, err := store.versionDirectory(liveName(id))
		if err != nil {
			return err
		}
		versions, err := view.liveVersions(id)
		if err == nil && versions[len(versions)-1] == base {
			err = s.advanceView(ctx, view, dest, append(versions, next), files)
		}
		view.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (view *Scope) liveVersions(id uint) ([]uint, error) {
	data, err := view.root.ReadFile("versions")
	var ids []uint
	if err != nil || json.Unmarshal(data, &ids) != nil || len(ids) == 0 || ids[0] != id || slices.Contains(ids, 0) {
		return nil, ErrRestricted
	}
	return ids, nil
}

// Include every version still supplying files in mount counts and retirement
// checks. Resolve the path from the owner and version, never from client input.
func LiveVersions(owner uint, m instance.DatasetMount, model bool) ([]uint, error) {
	if m.Visibility != instance.DatasetPrivate || owner == 0 {
		return nil, nil
	}
	id, ok := instance.DatasetVersionID(m.Reference)
	parent := versionStore
	if model {
		parent = ".models"
		id, ok = instance.ModelVersionID(m.Reference)
	}
	collection, _ := datasetCollectionPath(instance.DatasetPrivate, owner)
	storage, root := "hdd", DatasetRoot()
	if !model && IsSSDPath(m.Source) {
		storage, root = "ssd", SSDRoot
	}
	if !ok || m.Source != path.Join(root, collection, parent, liveName(id), "files") {
		return nil, nil
	}
	scope, err := OpenDatasetStorage(instance.DatasetPrivate, owner, false, storage)
	if err != nil {
		return nil, err
	}
	defer scope.Close()
	view, err := scope.versionDirectory(parent + "/" + liveName(id))
	if err != nil {
		return nil, err
	}
	defer view.Close()
	ids, err := view.liveVersions(id)
	if err != nil {
		return nil, err
	}
	return ids[1:], nil
}

func (s *Scope) advanceView(ctx context.Context, view *Scope, dest string, versions []uint, files []TransferFile) error {
	root := view.root
	if err := checkLiveDir(path.Join(view.datasetPath, "files")); err != nil {
		return err
	}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.transferPath(f.Path) != nil {
			return ErrPath
		}
		parent := "files"
		parts := strings.Split(f.Path, "/")
		for _, part := range parts[:len(parts)-1] {
			parent = path.Join(parent, part)
			if err := root.Mkdir(parent, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
			if err := GrantModelRead(path.Join(view.datasetPath, parent), true); err != nil {
				return err
			}
		}
		file := "files/" + f.Path
		// Only link from the verified immutable tree, never from an upload stage.
		// Link cannot replace a file, and a retry must find the very same inode.
		src := dest + "/" + f.Path
		pin, err := s.openPinned(src)
		if err != nil {
			return err
		}
		info, err := pin.Stat()
		pin.Close()
		if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size || !ModelReadable(path.Join(s.datasetPath, src), info) {
			return ErrTransferContent
		}
		target := strings.TrimPrefix(view.datasetPath, s.datasetPath+"/") + "/" + file
		if err = s.root.Link(src, target); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		actual, err := root.Lstat(file)
		if err != nil || !os.SameFile(info, actual) {
			return ErrTransferContent
		}
	}
	data, err := json.Marshal(versions)
	if err != nil {
		return err
	}
	if err := root.WriteFile("next", data, 0600); err != nil {
		return err
	}
	if err := root.Rename("next", "versions"); err != nil {
		return err
	}
	return syncDir(root, ".")
}

// LibraryLinkCheck permits only extra links accounted for by the private
// store's service-owned views at the same relative path. Arbitrary links,
// including a second name inside the catalog itself, still fail validation.
// The caller must close the check after the directory scan.
type LibraryLinkCheck struct {
	dir   string
	store *Scope
	views []string
}

func CheckLibraryLinks(dir string) *LibraryLinkCheck { return &LibraryLinkCheck{dir: dir} }

func (c *LibraryLinkCheck) Close() {
	if c.store != nil {
		c.store.Close()
	}
}

func (c *LibraryLinkCheck) Valid(name string, info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink == 0 {
		return false
	}
	if stat.Nlink == 1 {
		return true
	}
	if !info.Mode().IsRegular() || int(stat.Uid) != os.Geteuid() || !fs.ValidPath(name) {
		return false
	}
	if c.store == nil && !c.load() {
		return false
	}
	links := uint64(1)
	for _, view := range c.views {
		f, err := c.store.openPinned(view + "/files/" + name)
		if err != nil {
			continue
		}
		other, err := f.Stat()
		f.Close()
		if err == nil && os.SameFile(info, other) {
			links++
		}
	}
	return links == uint64(stat.Nlink)
}

func (c *LibraryLinkCheck) load() bool {
	parent := path.Dir(c.dir)
	collection := path.Dir(parent)
	owner, ok := instance.ModelVersionID(path.Base(collection))
	storage, root := "hdd", DatasetRoot()
	if IsSSDPath(collection) && path.Base(parent) == versionStore {
		storage, root = "ssd", SSDRoot
	}
	if !ok || collection != path.Join(root, datasetCollections, "private", versionName(owner)) {
		return false
	}
	scope, err := OpenDatasetStorage(instance.DatasetPrivate, owner, false, storage)
	if err != nil {
		return false
	}
	defer scope.Close()
	if !scope.privateVersion(path.Base(parent) + "/" + path.Base(c.dir)) {
		return false
	}
	store, err := scope.versionDirectory(path.Base(parent))
	if err != nil {
		return false
	}
	entries, err := fs.ReadDir(store.root.FS(), ".")
	if err != nil {
		store.Close()
		return false
	}
	c.store = store
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		for _, prefix := range []string{".live-", ".creating-"} {
			if suffix, ok := strings.CutPrefix(entry.Name(), prefix); ok {
				n, err := strconv.ParseUint(suffix, 10, strconv.IntSize)
				if err == nil && n != 0 && versionName(uint(n)) == suffix {
					c.views = append(c.views, entry.Name())
				}
			}
		}
	}
	return true
}

func (s *Scope) RemoveLiveMount(storeName string, id uint) error {
	if id == 0 || (storeName != versionStore && storeName != ".models") {
		return ErrPath
	}
	liveMu.Lock()
	defer liveMu.Unlock()
	store, err := s.versionDirectory(storeName)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer store.Close()
	if err = store.removeVersionTree(".creating-" + versionName(id)); err != nil {
		return err
	}
	return store.removeVersionTree(liveName(id))
}

// ReleaseLiveMount removes only an authenticated, now unused bind source.
func (s *Scope) ReleaseLiveMount(m instance.DatasetMount) error {
	if m.Visibility != instance.DatasetPrivate {
		return nil
	}
	parent := versionStore
	id, ok := instance.DatasetVersionID(m.Reference)
	if !ok {
		parent = ".models"
		id, ok = instance.ModelVersionID(m.Reference)
	}
	if !ok || m.Source != path.Join(s.datasetPath, parent, liveName(id), "files") {
		return nil
	}
	return s.RemoveLiveMount(parent, id)
}
