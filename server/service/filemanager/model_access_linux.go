package filemanager

import (
	"encoding/binary"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

const modelReaderGID = 999999

// LibraryRoot returns the validated collection path for server-side storage.
// Dot-prefixed children remain inaccessible through the file manager.
func (s *Scope) LibraryRoot() string { return s.datasetPath }

// GrantModelRead is only for verified files under the protected collection.
// An installation without CAP_CHOWN uses the same named ACL as datasets.
func GrantModelRead(name string, dir bool) error {
	mode := os.FileMode(0640)
	if dir {
		mode = 0750
	}
	f, err := os.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() != dir || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return ErrRestricted
	}
	if info.Sys().(*syscall.Stat_t).Gid != modelReaderGID && f.Chown(-1, modelReaderGID) != nil {
		return datasetReaderACL(f, dir)
	}
	return f.Chmod(mode)
}

// ModelReadable checks effective read and directory search permissions for
// the dedicated supplementary group, without changing a broken binding.
func ModelReadable(name string, info os.FileInfo) bool {
	st := info.Sys().(*syscall.Stat_t)
	mode := info.Mode().Perm()
	if int(st.Uid) != os.Geteuid() || mode&0022 != 0 {
		return false
	}
	need := os.FileMode(4)
	if info.IsDir() {
		need = 5
	}
	if mode&need == need {
		return true
	}
	if (mode>>3)&need != need {
		return false
	}
	var acl [256]byte
	n, err := unix.Lgetxattr(name, "system.posix_acl_access", acl[:])
	if err == unix.ENODATA || err == unix.ENOTSUP {
		return st.Gid == modelReaderGID
	}
	if err != nil || n < 4 || binary.LittleEndian.Uint32(acl[:]) != 2 {
		return false
	}
	for off := 4; off+8 <= n; off += 8 {
		entry := acl[off : off+8]
		tag := binary.LittleEndian.Uint16(entry)
		const groupObject, namedGroup = 4, 8 // linux/posix_acl.h
		if tag == namedGroup && binary.LittleEndian.Uint32(entry[4:]) == modelReaderGID || tag == groupObject && st.Gid == modelReaderGID {
			if os.FileMode(binary.LittleEndian.Uint16(entry[2:]))&need == need {
				return true
			}
		}
	}
	return false
}
