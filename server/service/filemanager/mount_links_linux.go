package filemanager

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// MountLinks describes the two read-only trees inside a personal container.
// Never resolve these absolute targets in the host's mount namespace.
type MountLinks struct {
	Datasets bool
	Models   bool
}

func mountLinkNames(tree string) [2]string {
	return [2]string{tree, tree + "-mounted"}
}

// EnsureMountLinks only creates missing entries. Symlink fails atomically if
// a user creates a file, directory or even a dangling link at the same name.
func (s *Scope) EnsureMountLinks(links MountLinks) error {
	if s.runtimeID <= 0 || s.host {
		return ErrRestricted
	}
	ensure := func(tree string, mounted bool) error {
		if !mounted {
			return nil
		}
		names := mountLinkNames(tree)
		for _, name := range names {
			if target, err := s.root.Readlink(name); err == nil && target == "/"+tree {
				return nil
			}
		}
		for _, name := range names {
			if err := s.root.Symlink("/"+tree, name); !errors.Is(err, fs.ErrExist) {
				return err
			}
		}
		return ErrConflict
	}
	return errors.Join(ensure("datasets", links.Datasets), ensure("models", links.Models))
}

// Platform links keep the service UID. A user's own links, even with the
// same target, must survive workspace reuse and copying.
func managedMountLink(name, target string, info fs.FileInfo) bool {
	if info.Mode()&os.ModeSymlink == 0 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return false
	}
	for _, tree := range []string{"datasets", "models"} {
		if target == "/"+tree && (name == tree || name == tree+"-mounted") {
			return true
		}
	}
	return false
}

// PruneIdleMountLinks runs only while a retained directory is reserved and
// its new container has not started. Serialize with web/SFTP mutations.
func (s *Scope) PruneIdleMountLinks(links MountLinks) error {
	if s.runtimeID <= 0 || s.host {
		return ErrRestricted
	}
	mutation.Lock()
	defer mutation.Unlock()
	var result error
	for tree, mounted := range map[string]bool{"datasets": links.Datasets, "models": links.Models} {
		if mounted {
			continue
		}
		for _, name := range mountLinkNames(tree) {
			info, err := s.root.Lstat(name)
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				continue
			}
			if target, err := s.root.Readlink(name); err == nil && managedMountLink(name, target, info) {
				result = errors.Join(result, s.root.Remove(name))
			}
		}
	}
	return result
}
