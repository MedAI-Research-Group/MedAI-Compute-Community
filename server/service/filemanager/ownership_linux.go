package filemanager

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// WorkspaceOwner reports the numeric owner of the pinned root.
func (s *Scope) WorkspaceOwner() (int, int, error) {
	info, err := s.root.Stat(".")
	if err != nil {
		return 0, 0, err
	}
	owner := info.Sys().(*syscall.Stat_t)
	return int(owner.Uid), int(owner.Gid), nil
}

// BindOwner checks the already pinned root. Never repair a mismatched
// existing workspace by recursively changing its ownership.
func (s *Scope) BindOwner(id int) error {
	uid, gid, err := s.WorkspaceOwner()
	if err != nil {
		return err
	}
	if id <= 0 || uid != id || gid != id {
		return ErrRestricted
	}
	s.runtimeID = id
	return nil
}

func (storage *WorkspaceStorage) CreateOwned(name string, id int) error {
	if id <= 0 {
		return ErrRestricted
	}
	if err := storage.Create(name); err != nil {
		return err
	}
	root := storage.scope.root
	if err := ownDirectory(root, name, id); err != nil {
		_ = root.Remove(name)
		return fmt.Errorf("无法设置个人工作目录属主，请联系管理员检查存储和服务权限: %w", err)
	}
	return nil
}

func ownDirectory(root *os.Root, name string, id int) error {
	file, err := root.OpenFile(name, unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return ErrRestricted
	}
	if err := file.Chown(id, id); err != nil {
		return err
	}
	info, err = file.Stat()
	if err != nil {
		return err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if int(stat.Uid) != id || int(stat.Gid) != id || info.Mode().Perm() != 0700 || !canWrite(file, true) {
		return ErrRestricted
	}
	return nil
}
