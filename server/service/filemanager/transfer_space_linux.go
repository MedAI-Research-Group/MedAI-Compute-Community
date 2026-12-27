package filemanager

import (
	"math"

	"golang.org/x/sys/unix"
)

// TransferSpace returns bytes available to ordinary writers and the device
// shared by reservations, both from the same pinned filesystem.
func (s *Scope) TransferSpace() (int64, uint64, error) {
	f, err := s.root.Open(".")
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	fd := int(f.Fd())
	var stat unix.Stat_t
	var fs unix.Statfs_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return 0, 0, err
	}
	if err := unix.Fstatfs(fd, &fs); err != nil {
		return 0, 0, err
	}
	size := fs.Frsize
	if size == 0 {
		size = fs.Bsize
	}
	if size <= 0 || fs.Bavail > math.MaxInt64/uint64(size) || fs.Flags&unix.ST_RDONLY != 0 {
		return 0, 0, ErrRestricted
	}
	return int64(fs.Bavail) * int64(size), uint64(stat.Dev), nil
}
