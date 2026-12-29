package filemanager

import (
	"errors"
	"io"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Linux UAPI linux/quota.h, dqblk_xfs.h and fs.h. quotactl_fd binds both
// accounting and enforcement to the very filesystem holding the pinned root.
const (
	projectQuota                    = 2
	getQuota                        = 0x800007
	setQuota                        = 0x800008
	getStatus                       = 0x5808 // Q_XGETQSTATV
	projectAccountingAndEnforcement = 0x30
	projectInherit                  = 0x200
	getAttributes                   = 0x801c581f
	setAttributes                   = 0x401c5820
)

type diskQuota struct {
	HardKiB, SoftKiB, Bytes                            uint64
	InodeHard, InodeSoft, Inodes, BlockTime, InodeTime uint64
	Valid                                              uint32
}
type projectAttributes struct {
	Flags, ExtentSize, Extents, ID, CowExtentSize uint32
	Padding                                       [8]byte
}

func quota(fd, cmd, id uintptr, data unsafe.Pointer) error {
	_, _, errno := unix.Syscall6(unix.SYS_QUOTACTL_FD, fd, cmd<<8|projectQuota, id, uintptr(data), 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func attributes(fd, cmd uintptr, a *projectAttributes) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, cmd, uintptr(unsafe.Pointer(a)))
	if errno != 0 {
		return errno
	}
	return nil
}

// ProjectQuota keeps zero as a read-only request. Workspaces always require
// a positive limit, even when libraries on the same mount are uncapped.
func (s *Scope) ProjectQuota(id uint32, limitGiB int64) (int64, uint64, error) {
	return s.projectQuota(id, limitGiB, false, false)
}

// UncappedLibraryUsage keeps project accounting and inheritance intact. Only
// library project IDs may have their block limits cleared, never project zero.
func (s *Scope) UncappedLibraryUsage(id uint32, clearLimit bool) (uint64, error) {
	if id <= 2000000 || id > 3000000 {
		return 0, ErrRestricted
	}
	_, used, err := s.projectQuota(id, 0, true, clearLimit)
	return used, err
}

func (s *Scope) projectQuota(id uint32, limitGiB int64, uncapped, clearLimit bool) (int64, uint64, error) {
	f, err := s.root.Open(".")
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	var fs unix.Statfs_t
	if id == 0 || unix.Fstatfs(int(f.Fd()), &fs) != nil || (fs.Type != unix.XFS_SUPER_MAGIC && fs.Type != unix.EXT4_SUPER_MAGIC) {
		return 0, 0, ErrRestricted
	}
	status := struct {
		Version, Pad byte
		Flags        uint16
		Rest         [31]uint64
	}{Version: 1}
	if err := quota(f.Fd(), getStatus, 0, unsafe.Pointer(&status)); err != nil || status.Flags&projectAccountingAndEnforcement != projectAccountingAndEnforcement {
		return 0, 0, ErrRestricted
	}
	var q diskQuota
	if limitGiB > 0 {
		q = diskQuota{HardKiB: uint64(limitGiB) << 20, Valid: 1}
		if err := quota(f.Fd(), setQuota, uintptr(id), unsafe.Pointer(&q)); err != nil {
			return 0, 0, err
		}
	}
	read := func() error {
		q = diskQuota{}
		err := quota(f.Fd(), getQuota, uintptr(id), unsafe.Pointer(&q))
		if uncapped && errors.Is(err, unix.ENOENT) && fs.Type == unix.XFS_SUPER_MAGIC {
			// XFS can drop a project record when it has no limits or usage.
			q = diskQuota{Valid: 1}
			return nil
		}
		return err
	}
	if err := read(); err != nil {
		return 0, 0, err
	}
	if uncapped {
		if clearLimit && q.Valid&1 != 0 && (q.HardKiB != 0 || q.SoftKiB != 0) {
			q = diskQuota{Valid: 1}
			if err := quota(f.Fd(), setQuota, uintptr(id), unsafe.Pointer(&q)); err != nil {
				return 0, 0, err
			}
			if err := read(); err != nil {
				return 0, 0, err
			}
		}
		if q.Valid&1 == 0 || q.HardKiB != 0 || q.SoftKiB != 0 {
			return 0, 0, ErrRestricted
		}
		return 0, q.Bytes, nil
	}
	if q.Valid&1 == 0 || q.HardKiB == 0 || q.HardKiB%(1<<20) != 0 || limitGiB > 0 && q.HardKiB != uint64(limitGiB)<<20 {
		return 0, 0, ErrRestricted
	}
	return int64(q.HardKiB >> 20), q.Bytes, nil
}

// BindProject may initialize only an empty, unassigned root. Legacy content
// must be migrated offline. Never follow symlinks or relabel existing data.
func (s *Scope) BindProject(id uint32, initialize bool) error {
	f, err := s.root.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	var a projectAttributes
	if id == 0 || attributes(f.Fd(), getAttributes, &a) != nil {
		return ErrRestricted
	}
	if initialize && a.ID == 0 {
		if _, err := f.Readdirnames(1); !errors.Is(err, io.EOF) {
			return ErrRestricted
		}
		a.ID = id
		a.Flags |= projectInherit
		if err := attributes(f.Fd(), setAttributes, &a); err != nil {
			return err
		}
		a = projectAttributes{}
		if err := attributes(f.Fd(), getAttributes, &a); err != nil {
			return err
		}
	}
	if a.ID != id || a.Flags&projectInherit == 0 {
		return ErrRestricted
	}
	s.sameMount = true
	return nil
}

func (s *Scope) SameFilesystem(other *Scope) bool {
	a, err := s.root.Stat(".")
	if err != nil {
		return false
	}
	b, err := other.root.Stat(".")
	return err == nil && a.Sys().(*syscall.Stat_t).Dev == b.Sys().(*syscall.Stat_t).Dev
}

// PersonalOwner is available only after BindOwner verified both IDs.
func (s *Scope) PersonalOwner() int { return s.runtimeID }

// InspectProject reads a pinned inode without changing project accounting.
func InspectProject(file *os.File) (uint32, bool, error) {
	var a projectAttributes
	err := attributes(file.Fd(), getAttributes, &a)
	return a.ID, a.Flags&projectInherit != 0, err
}
