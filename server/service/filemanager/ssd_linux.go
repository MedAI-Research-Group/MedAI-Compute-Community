package filemanager

import (
	"golang.org/x/sys/unix"
	"os"
	"path"
	"strings"
)

const SSDRoot = "/srv/medaissd"
const SSDLimit int64 = 1 << 40

func IsSSDPath(p string) bool { return strings.HasPrefix(p, SSDRoot+"/") }

func (s *Scope) publicCollection() bool {
	return s.datasetPath == path.Join(DatasetRoot(), datasetCollections, "public") || s.datasetPath == path.Join(SSDRoot, datasetCollections, "public")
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
