package instance

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"golang.org/x/sys/unix"
)

// Copy only into a private, journaled sibling. A crash releases an unfinished
// unnamed inode. A retry never truncates, deletes or relabels a published file.
func stageTree(r MigrationItem) error {
	if err := os.Mkdir(r.Stage, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	var parent, stage unix.Statx_t
	if unix.Statx(unix.AT_FDCWD, filepath.Dir(r.Stage), 0, unix.STATX_MNT_ID, &parent) != nil || unix.Statx(unix.AT_FDCWD, r.Stage, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &stage) != nil || stage.Mnt_id != parent.Mnt_id {
		return unsafeFiles
	}
	scope, err := filemanager.OpenWorkspace(r.Stage)
	if err != nil {
		return err
	}
	defer scope.Close()
	if err := scope.BindProject(uint32(r.Target), true); err != nil {
		return err
	}
	links := map[uint64]string{}
	err = filepath.WalkDir(r.Path, func(src string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(r.Path, src)
		if err != nil {
			return err
		}
		dst := filepath.Join(r.Stage, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode().Perm()
		if d.IsDir() {
			if rel == "." {
				mode = 0700
			} else if err := os.Mkdir(dst, 0700); err != nil && !os.IsExist(err) {
				return err
			}
			dir, e := os.Lstat(dst)
			if e != nil || !dir.IsDir() {
				return unsafeFiles
			}
			var child unix.Statx_t
			if unix.Statx(unix.AT_FDCWD, dst, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &child) != nil || child.Mnt_id != parent.Mnt_id {
				return unsafeFiles
			}
			st := dir.Sys().(*syscall.Stat_t)
			if int(st.Uid) != os.Geteuid() && int(st.Uid) != r.Target {
				return unsafeFiles
			}
			if err := os.Chown(dst, r.Target, r.Target); err != nil {
				return err
			}
			return os.Chmod(dst, mode)
		}
		if !info.Mode().IsRegular() {
			return unsafeFiles
		}
		ino := info.Sys().(*syscall.Stat_t).Ino
		prev := links[ino]
		if prev == "" {
			links[ino] = dst
		}
		if existing, e := os.Lstat(dst); e == nil {
			if !existing.Mode().IsRegular() {
				return unsafeFiles
			}
			return nil // whole tree is hashed again before exchange
		} else if !os.IsNotExist(e) {
			return e
		}
		if prev != "" {
			return os.Link(prev, dst)
		}
		input, err := os.Open(src)
		if err != nil {
			return err
		}
		defer input.Close()
		fd, err := unix.Open(filepath.Dir(dst), unix.O_TMPFILE|unix.O_WRONLY|unix.O_CLOEXEC, 0600)
		if err != nil {
			return err
		}
		output := os.NewFile(uintptr(fd), dst)
		defer output.Close()
		if _, err = io.Copy(output, input); err != nil {
			return err
		}
		if err = output.Chown(r.Target, r.Target); err != nil {
			return err
		}
		if err = output.Chmod(mode); err != nil {
			return err
		}
		if err = output.Sync(); err != nil {
			return err
		}
		return unix.Linkat(fd, "", unix.AT_FDCWD, dst, unix.AT_EMPTY_PATH)
	})
	return err
}

func verifiedCopy(r MigrationItem, path string) bool {
	t, err := inspectTree(path)
	info, e := os.Lstat(path)
	return err == nil && e == nil && info.Mode().Perm() == 0700 && t.uid == r.Target && t.gid == r.Target && t.project == uint32(r.Target) && t.digest == r.Digest
}
func verifiedOriginal(r MigrationItem, path string) bool {
	t, err := inspectTree(path)
	return err == nil && t.uid == r.UID && t.gid == r.GID && t.project == 0 && t.digest == r.Digest
}
