package filemanager

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"golang.org/x/sys/unix"
)

const versionStore = ".medai-versions"

func DatasetVersionDirectory(id uint) string { return versionStore + "/" + versionName(id) }

// Exclude registered roots from unversioned file management, including
// uploads and both sides of a rename. Stored container bindings use a separate scope.
func (s *Scope) ExcludeRegisteredRoots(names []string) {
	s.registeredRoots = make(map[string]bool, len(names))
	for _, name := range names {
		s.registeredRoots[name] = true
	}
}

// Only one existing direct child of the public collection can be registered.
func (s *Scope) registeredName(v instance.DatasetVersion) (string, error) {
	name := v.InPlacePath
	normalized, err := s.normalize(name)
	if v.Visibility != instance.DatasetPublic || v.OwnerID != 0 || v.ID == 0 ||
		s.datasetPath != filepath.Join(DatasetRoot(), datasetCollections, "public") ||
		err != nil || name != normalized || strings.Contains(name, "/") ||
		strings.HasPrefix(name, ".") || s.allowed(name) != nil {
		return "", ErrRestricted
	}
	return name, nil
}

func (s *Scope) OpenRegisteredVersion(v instance.DatasetVersion) (*Scope, error) {
	if v.InPlacePath == "" {
		return s.OpenDatasetVersion(v.ID)
	}
	name, err := s.registeredName(v)
	if err != nil {
		return nil, err
	}
	f, err := s.openPinned(name)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(fdPath(f))
	if err != nil {
		f.Close()
		return nil, err
	}
	return &Scope{root: root, workspaceHandle: f, datasetPath: filepath.Join(s.datasetPath, name)}, nil
}

func (s *Scope) versionDirectory(name string) (*Scope, error) {
	f, err := s.openPinned(name)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && (!info.IsDir() || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() || info.Mode().Perm()&0022 != 0) {
		err = ErrRestricted
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	root, err := os.OpenRoot(fdPath(f))
	if err != nil {
		f.Close()
		return nil, err
	}
	return &Scope{root: root, workspaceHandle: f, datasetPath: filepath.Join(s.datasetPath, name)}, nil
}

func (s *Scope) versions(create bool) (*Scope, error) {
	return s.libraryStore(versionStore, create)
}

func (s *Scope) libraryStore(dir string, create bool) (*Scope, error) {
	if s.datasetPath == "" || s.workspaceHandle == nil || strings.Contains(s.datasetPath, "/"+dir+"/") {
		return nil, ErrRestricted
	}
	if create {
		if err := s.root.Mkdir(dir, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	store, err := s.versionDirectory(dir)
	if err != nil {
		return nil, err
	}
	info, err := store.workspaceHandle.Stat()
	if err != nil || info.Mode().Perm()&0077 != 0 {
		store.Close()
		return nil, ErrRestricted
	}
	return store, nil
}

func versionName(id uint) string { return strconv.FormatUint(uint64(id), 10) }

func publicationStage(id uint) string { return stagingPrefix + "publish-" + versionName(id) }

// OpenDatasetVersion pins a browsing root. Expose only read operations to callers.
func (s *Scope) OpenDatasetVersion(id uint) (*Scope, error) {
	if id == 0 {
		return nil, ErrPath
	}
	store, err := s.versions(false)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	return store.versionDirectory(versionName(id))
}

// Linux POSIX ACL v2: service owner, owning group, named reader, mask, other.
// Do not grant traversal on the parent collection or the version store.
func datasetReaderACL(f *os.File, dir bool) error {
	read := uint16(4)
	if dir {
		read = 5
	}
	acl := binary.LittleEndian.AppendUint32(nil, 2)
	for _, entry := range []struct {
		tag, perm uint16
		id        uint32
	}{
		{1, read | 2, ^uint32(0)}, {4, 0, ^uint32(0)}, {8, read, 999999}, {16, read, ^uint32(0)}, {32, 0, ^uint32(0)},
	} {
		acl = binary.LittleEndian.AppendUint16(acl, entry.tag)
		acl = binary.LittleEndian.AppendUint16(acl, entry.perm)
		acl = binary.LittleEndian.AppendUint32(acl, entry.id)
	}
	if err := unix.Fsetxattr(int(f.Fd()), "system.posix_acl_access", acl, 0); err != nil {
		return err
	}
	if dir {
		return unix.Fsetxattr(int(f.Fd()), "system.posix_acl_default", acl, 0)
	}
	return nil
}

func (s *Scope) VerifyDatasetVersion(ctx context.Context, id uint) ([]instance.DatasetFile, error) {
	v, err := s.OpenDatasetVersion(id)
	if err != nil {
		return nil, err
	}
	defer v.Close()
	return v.scanVersion(ctx, nil, true)
}

// Pin and classify before reopening for I/O, so even a FIFO cannot block a scan.
func (s *Scope) scanVersion(ctx context.Context, dst *os.Root, grant bool) ([]instance.DatasetFile, error) {
	links := CheckLibraryLinks(s.datasetPath)
	defer links.Close()
	var files []instance.DatasetFile
	var visit func(string) error
	visit = func(name string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if name != "." {
			if err := s.transferPath(name); err != nil {
				return err
			}
		}
		pinned, err := s.openPinned(name)
		if err != nil {
			return err
		}
		defer pinned.Close()
		info, err := pinned.Stat()
		if err != nil {
			return err
		}
		st := info.Sys().(*syscall.Stat_t)
		if int(st.Uid) != os.Geteuid() || (!info.IsDir() && (!info.Mode().IsRegular() || !links.Valid(name, info))) {
			return ErrRestricted
		}
		f, err := os.Open(fdPath(pinned))
		if err != nil {
			return err
		}
		defer f.Close()
		if grant {
			if err := datasetReaderACL(f, info.IsDir()); err != nil {
				return err
			}
		}
		if info.IsDir() {
			if dst != nil && name != "." {
				if err := dst.Mkdir(name, 0700); err != nil {
					return err
				}
			}
			for {
				names, err := f.Readdirnames(128)
				if errors.Is(err, io.EOF) {
					if dst != nil {
						d, err := dst.Open(name)
						if err != nil {
							return err
						}
						defer d.Close()
						if err := datasetReaderACL(d, true); err != nil {
							return err
						}
						return d.Sync()
					}
					return nil
				}
				if err != nil {
					return err
				}
				for _, child := range names {
					if err := visit(filepath.Join(name, child)); err != nil {
						return err
					}
				}
			}
		}
		hash := sha256.New()
		var w io.Writer = hash
		var out *os.File
		if dst != nil {
			out, err = dst.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			defer out.Close()
			w = io.MultiWriter(PublicationWriter(ctx, out), hash)
		}
		size, err := io.Copy(w, transferReader{ctx, f})
		if err != nil {
			return err
		}
		if out != nil {
			if err := datasetReaderACL(out, false); err != nil {
				return err
			}
			if err := out.Sync(); err != nil {
				return err
			}
		}
		if size != info.Size() {
			return ErrTransferContent
		}
		files = append(files, instance.DatasetFile{Path: name, Size: size, SHA256: hex.EncodeToString(hash.Sum(nil))})
		return nil
	}
	if err := visit("."); err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, ErrTransferContent
	}
	slices.SortFunc(files, func(a, b instance.DatasetFile) int { return strings.Compare(a.Path, b.Path) })
	return files, ctx.Err()
}

// removeVersionTree only accepts a direct child of the pinned store. RemoveAll
// unlinks symlinks without following them; reject mounted subtrees first.
func (store *Scope) removeVersionTree(name string) error {
	v, err := store.versionDirectory(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer v.Close()
	mounted, err := hasSubMount(v.datasetPath)
	if err != nil {
		return err
	}
	if mounted {
		return ErrRestricted
	}
	if err := store.root.RemoveAll(name); err != nil {
		return err
	}
	return syncDir(store.root, ".")
}

func (s *Scope) RemoveDatasetVersion(id uint) error {
	if id == 0 {
		return ErrPath
	}
	store, err := s.versions(false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer store.Close()
	if id%2 == 1 {
		if err := store.removeVersionTree(publicationStage(id)); err != nil {
			return err
		}
	}
	if err := s.RemoveLiveMount(versionStore, id); err != nil {
		return err
	}
	return store.removeVersionTree(versionName(id))
}

// A deterministic, private staging slot allows crash recovery without charging
// for two copies. A crash after rename leaves a complete target to verify.
func (s *Scope) CopyDatasetVersion(ctx context.Context, source *Scope, sourceID, targetID uint, manifest []instance.DatasetFile) (result error) {
	if source == nil || targetID == 0 || targetID%2 == 0 || len(manifest) == 0 {
		return ErrPath
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	src, err := source.OpenDatasetVersion(sourceID)
	if err != nil {
		return err
	}
	defer src.Close()
	store, err := s.versions(true)
	if err != nil {
		return err
	}
	defer store.Close()
	return store.copyVerifiedTree(ctx, src, versionName(targetID), publicationStage(targetID), manifest)
}

func (store *Scope) copyVerifiedTree(ctx context.Context, src *Scope, name, stage string, manifest []instance.DatasetFile) (result error) {
	if err := store.removeVersionTree(stage); err != nil {
		return err
	}
	existing, err := store.versionDirectory(name)
	if err == nil {
		defer existing.Close()
		got, err := existing.scanVersion(ctx, nil, false)
		if err != nil {
			return err
		}
		if !slices.Equal(got, manifest) {
			return ErrExists
		}
		original, err := src.scanVersion(ctx, nil, false)
		if err != nil {
			return err
		}
		if !slices.Equal(original, manifest) {
			return ErrTransferContent
		}
		return syncDir(store.root, ".")
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := store.root.Mkdir(stage, 0700); err != nil {
		return err
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, store.removeVersionTree(stage))
		}
	}()
	dst, err := store.versionDirectory(stage)
	if err != nil {
		return err
	}
	defer dst.Close()
	got, err := src.scanVersion(ctx, dst.root, false)
	if err != nil {
		return err
	}
	if !slices.Equal(got, manifest) {
		return ErrTransferContent
	}
	fd := int(store.workspaceHandle.Fd())
	if err := unix.Renameat2(fd, stage, fd, name, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	return syncDir(store.root, ".")
}
