package filemanager

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// WorkspaceStorage operates on individual directories beneath a configured storage root.
type WorkspaceStorage struct {
	scope *Scope
}

func OpenWorkspaceStorage(path string) (*WorkspaceStorage, error) {
	scope, err := OpenWorkspace(path)
	if err != nil {
		return nil, err
	}
	scope.sameMount = true
	return &WorkspaceStorage{scope: scope}, nil
}

func (s *WorkspaceStorage) Close() { s.scope.Close() }

func checkStorageName(name string) error {
	if name == "." || !filepath.IsLocal(name) || filepath.Base(name) != name || strings.ContainsAny(name, "\\\x00") {
		return ErrPath
	}
	return nil
}

func (s *WorkspaceStorage) Open(name string) (*Scope, error) {
	if err := checkStorageName(name); err != nil {
		return nil, err
	}
	file, err := s.scope.openPinned(name)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(fdPath(file))
	if err != nil {
		file.Close()
		return nil, err
	}
	// DirEntry.Info can use the root's name after an open, so keep its descriptor path live.
	return &Scope{root: root, workspaceHandle: file, sameMount: true}, nil
}

func (s *WorkspaceStorage) Create(name string) error {
	if err := checkStorageName(name); err != nil {
		return err
	}
	return s.scope.root.Mkdir(name, 0700)
}

// RemoveEmpty rolls back a failed allocation without unlinking files written
// by an entrypoint that ran before the initial health check.
func (s *WorkspaceStorage) RemoveEmpty(name string) error {
	if err := checkStorageName(name); err != nil {
		return err
	}
	return s.scope.root.Remove(name)
}

func (s *WorkspaceStorage) Remove(name string) error {
	workspace, err := s.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer workspace.Close()
	parent, err := s.scope.openPinned(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	if !canWrite(parent, true) {
		return fs.ErrPermission
	}
	mounted, err := hasSubMount(filepath.Join(s.scope.root.Name(), name))
	if err != nil {
		return err
	}
	if mounted {
		return ErrRestricted
	}
	// Detect inaccessible subdirectories before unlinking anything.
	if err := fs.WalkDir(workspace.root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.IsDir() {
			return err
		}
		file, err := workspace.openPinned(path)
		if err != nil {
			return err
		}
		defer file.Close()
		if !canWrite(file, true) {
			return fs.ErrPermission
		}
		return nil
	}); err != nil {
		return err
	}
	expected, err := workspace.root.Stat(".")
	if err != nil {
		return err
	}
	actual, err := s.scope.root.Lstat(name)
	if err != nil || !os.SameFile(expected, actual) {
		return ErrConflict
	}
	return s.scope.root.RemoveAll(name)
}

// CopyContents copies data into a new, private directory. Links inside the copy never share
// file data with the source, and symbolic links are copied without resolving their targets.
func (s *Scope) CopyContents(destination *Scope) error {
	links := make(map[[2]uint64]string)
	directories := make(map[string]fs.FileInfo)
	err := fs.WalkDir(s.root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := s.root.Readlink(name)
			if err != nil {
				return err
			}
			if s.runtimeID != 0 && managedMountLink(name, target, info) {
				return nil // The destination instance gets its own mount selection.
			}
			return destination.root.Symlink(target, name)
		}
		source, _, err := s.pin(name, info)
		if err != nil {
			return err
		}
		defer source.Close()
		if info.IsDir() {
			directories[name] = info
			if name == "." {
				return nil
			}
			return destination.root.Mkdir(name, 0700)
		}
		if !info.Mode().IsRegular() {
			return ErrNotFile
		}
		stat := info.Sys().(*syscall.Stat_t)
		if stat.Nlink > 1 {
			key := [2]uint64{stat.Dev, stat.Ino}
			if previous := links[key]; previous != "" {
				return destination.root.Link(previous, name)
			}
			links[key] = name
		}
		return copyWorkspaceFile(source, destination.root, name, info)
	})
	if err != nil {
		return err
	}
	for name, original := range directories {
		current, err := s.root.Lstat(name)
		if err != nil || !os.SameFile(original, current) || !current.ModTime().Equal(original.ModTime()) {
			return ErrConflict
		}
		if err := destination.root.Chtimes(name, original.ModTime(), original.ModTime()); err != nil {
			return err
		}
	}
	if s.runtimeID != 0 {
		// The unpublished copy is service-only until all entries are ready.
		// Lchown preserves links without touching their targets.
		if err := fs.WalkDir(destination.root.FS(), ".", func(name string, _ fs.DirEntry, err error) error {
			if err != nil || name == "." {
				return err
			}
			return destination.root.Lchown(name, s.runtimeID, s.runtimeID)
		}); err != nil {
			return err
		}
		return destination.root.Chown(".", s.runtimeID, s.runtimeID)
	}
	return nil
}

func copyWorkspaceFile(source *os.File, destination *os.Root, name string, info fs.FileInfo) error {
	input, err := os.Open(fdPath(source))
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := destination.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer output.Close()
	if _, err := io.CopyN(output, input, info.Size()); err != nil {
		return err
	}
	current, err := input.Stat()
	if err != nil || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return ErrConflict
	}
	if err := output.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	if err := destination.Chtimes(name, info.ModTime(), info.ModTime()); err != nil {
		return err
	}
	return output.Sync()
}

func (s *WorkspaceStorage) Usage(ctx context.Context, name string) (Usage, error) {
	workspace, err := s.Open(name)
	if err != nil {
		return Usage{}, err
	}
	defer workspace.Close()
	mounted, err := hasSubMount(filepath.Join(s.scope.root.Name(), name))
	if err != nil {
		return Usage{}, err
	}
	if mounted {
		return Usage{}, ErrRestricted
	}
	return workspace.Usage(ctx)
}
