package filemanager

import (
	"os"
	"path"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"golang.org/x/sys/unix"
)

const SSDRoot = "/srv/medaissd"
const SSDLimit int64 = 1 << 40

func IsSSDPath(p string) bool { return strings.HasPrefix(p, SSDRoot+"/") }

func (s *Scope) publicCollection() bool {
	return s.datasetPath == path.Join(DatasetRoot(), datasetCollections, "public") || s.datasetPath == path.Join(SSDRoot, datasetCollections, "public")
}

// Older containers bind a public directory by name. Accept that exact saved
// source only when the operator mounted the registered SSD directory there
// read-only. New selections and all browsing still use the regular resolver.
func (s *Scope) storedPublicProjection(v instance.DatasetVersion) (*os.File, error) {
	if v.Storage != "ssd" || v.StorageMove != "" || s.datasetPath != path.Join(DatasetRoot(), datasetCollections, "public") {
		return nil, ErrRestricted
	}
	name, err := s.registeredName(v)
	if err != nil {
		return nil, err
	}
	ssd, err := OpenDatasetStorage(instance.DatasetPublic, 0, false, "ssd")
	if err != nil {
		return nil, err
	}
	defer ssd.Close()
	pinned, err := ssd.openPinned(name)
	if err != nil {
		return nil, err
	}
	defer pinned.Close()
	return s.readOnlyProjection(name, pinned)
}

func (s *Scope) readOnlyProjection(name string, expected *os.File) (*os.File, error) {
	if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
		return nil, ErrRestricted
	}
	dir, err := s.root.OpenFile(name, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	want, e1 := expected.Stat()
	got, e2 := dir.Stat()
	var fs unix.Statfs_t
	if e1 != nil || e2 != nil || !os.SameFile(want, got) || unix.Fstatfs(int(dir.Fd()), &fs) != nil || fs.Flags&unix.ST_RDONLY == 0 {
		dir.Close()
		return nil, ErrRestricted
	}
	return dir, nil
}

// Never fall through to the host filesystem if the dedicated volume is offline.
func SSDReady() bool {
	if os.Getenv("MEDAI_DATASET_SSD") != "1" {
		return false
	}
	var stat unix.Stat_t
	var fs unix.Statfs_t
	if unix.Lstat(SSDRoot, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFDIR || unix.Statfs(SSDRoot, &fs) != nil || fs.Type != unix.XFS_SUPER_MAGIC || fs.Flags&unix.ST_RDONLY != 0 {
		return false
	}
	backing, err := os.ReadFile("/sys/dev/block/" + versionName(uint(unix.Major(stat.Dev))) + ":" + versionName(uint(unix.Minor(stat.Dev))) + "/loop/backing_file")
	return err == nil && strings.TrimSpace(string(backing)) == "/var/lib/medai-volumes/datasets.xfs" && fs.Blocks*uint64(fs.Bsize) <= uint64(SSDLimit)
}
