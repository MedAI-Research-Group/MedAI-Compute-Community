package filemanager

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"syscall"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

// The host's old /data/datasets is normally hidden by the service bind mount.
// Only expose an explicitly configured archive, never a path supplied by HTTP.
const DatasetHistory = "/run/medai-dataset-history"

type TreeProof struct {
	Dev, Inode         uint64
	KeepDev, KeepInode uint64
	Files              int
	Size, Blocks       int64
	Seal               string
}

var ErrDifferent = errors.New("目录内容不同")
var ErrHistoryStaged = errors.New("历史目录存在上次清理留下的暂存文件")

func OpenPublicVersion(v instance.DatasetVersion) (*Scope, error) {
	if v.ID == 0 || v.Visibility != instance.DatasetPublic || v.OwnerID != 0 || v.StorageMove != "" {
		return nil, ErrRestricted
	}
	s, err := OpenDatasetStorage(v.Visibility, 0, false, v.Storage)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	return s.OpenRegisteredVersion(v)
}

func historyRoot() (*Scope, error) {
	if os.Getenv("MEDAI_DATASET_HISTORY") != "1" {
		return nil, ErrRestricted
	}
	return openArchive(DatasetHistory)
}

func openArchive(dir string) (*Scope, error) {
	// Require a separate bind. Exclude the live dataset and SSD roots.
	if dir == DatasetHistory {
		id, err := os.Lstat(dir)
		if err != nil {
			return nil, err
		}
		for _, other := range []string{DatasetRoot(), SSDRoot, path.Dir(dir), "/"} {
			if f, e := os.Stat(other); e == nil && os.SameFile(f, id) {
				return nil, ErrRestricted
			}
		}
		parent, err := os.Open(path.Dir(dir))
		if err != nil {
			return nil, err
		}
		defer parent.Close()
		base, err := os.Open(dir)
		if err != nil {
			return nil, err
		}
		defer base.Close()
		a, e1 := mountID(parent)
		b, e2 := mountID(base)
		if e1 != nil || e2 != nil || a == b {
			return nil, ErrRestricted
		}
	}
	s, err := OpenWorkspace(dir)
	if err != nil {
		return nil, err
	}
	s.datasetPath = dir
	return s, nil
}

func archiveName(name string) bool {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	parent, base := path.Split(name)
	if strings.HasPrefix(base, ".") {
		return false
	}
	return parent == "" || parent == datasetCollections+"/public/" || parent == datasetCollections+"/public/"+versionStore+"/"
}

func (s *Scope) archiveDir(name string) (*Scope, error) {
	f, err := s.openPinned(name)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(fdPath(f))
	if err != nil {
		f.Close()
		return nil, err
	}
	return &Scope{root: root, workspaceHandle: f, datasetPath: path.Join(s.datasetPath, name)}, nil
}

func HistoryDirs() ([]string, int, error) {
	s, err := historyRoot()
	if err != nil {
		return nil, 0, err
	}
	defer s.Close()
	return s.historyDirs()
}
func (s *Scope) historyDirs() ([]string, int, error) {
	var names []string
	skipped := 0
	for _, p := range []string{".", datasetCollections + "/public", datasetCollections + "/public/" + versionStore} {
		d, err := s.archiveDir(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, skipped, err
		}
		entries, err := fs.ReadDir(d.root.FS(), ".")
		d.Close()
		if err != nil {
			return nil, skipped, err
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), stagingPrefix+"duplicate-") {
				return nil, skipped, ErrHistoryStaged
			}
			name := path.Join(p, e.Name())
			if !archiveName(name) {
				continue
			}
			if e.Type()&os.ModeSymlink != 0 {
				skipped++
				continue
			}
			if !e.IsDir() {
				continue
			}
			sub, err := s.archiveDir(name)
			if err != nil {
				skipped++
				continue
			}
			sub.Close()
			names = append(names, name)
		}
	}
	return names, skipped, nil
}

func OpenHistoryDir(name string) (*Scope, error) {
	if !archiveName(name) {
		return nil, ErrRestricted
	}
	s, err := historyRoot()
	if err != nil {
		return nil, err
	}
	defer s.Close()
	return s.archiveDir(name)
}

// Check legacy references even for stopped instances and old public aliases.
func HistoryIdle(name string, instances []instance.Instance) bool {
	if !archiveName(name) {
		return false
	}
	s, err := historyRoot()
	if err != nil {
		return false
	}
	defer s.Close()
	return s.historyIdle(name, instances)
}
func (s *Scope) historyIdle(name string, instances []instance.Instance) bool {
	base := path.Base(name)
	refs := []string{name, base, "public:" + base}
	if path.Base(path.Dir(name)) == versionStore {
		refs = append(refs, "public:@v/"+base)
	}
	matches := func(ref string) bool {
		for _, v := range refs {
			if ref == v || strings.HasPrefix(ref, v+"/") {
				return true
			}
		}
		return false
	}
	for _, i := range instances {
		for _, v := range i.MountedDatasets {
			if matches(v) {
				return false
			}
		}
		for _, m := range i.DatasetMounts {
			if matches(m.Reference) || matches(strings.TrimPrefix(m.Source, DatasetRoot()+"/")) {
				return false
			}
		}
	}
	for _, p := range []string{".", datasetCollections + "/public", datasetCollections + "/public/" + versionStore} {
		d, e := s.archiveDir(p)
		if errors.Is(e, fs.ErrNotExist) {
			continue
		}
		if e != nil {
			return false
		}
		defer d.Close()
		entries, e := fs.ReadDir(d.root.FS(), ".")
		if e != nil {
			return false
		}
		for _, entry := range entries {
			if entry.Type()&os.ModeSymlink == 0 {
				continue
			}
			dest, e := d.root.Readlink(entry.Name())
			if e != nil {
				return false
			}
			if !path.IsAbs(dest) {
				dest = path.Join(p, dest)
			}
			if matches(strings.TrimPrefix(path.Clean(dest), DatasetRoot()+"/")) || entry.Name() == base {
				return false
			}
		}
	}
	return true
}

func (s *Scope) MatchesRoot(dev, inode uint64) bool {
	info, err := s.root.Stat(".")
	if err != nil {
		return false
	}
	st := info.Sys().(*syscall.Stat_t)
	return st.Dev == dev && st.Ino == inode
}

// Compare each relative path with the retained tree. A historical directory
// may be an earlier subset. For managed versions the caller also requires
// equal file counts and size. No file names or hashes leave the service.
func (s *Scope) ProveTree(ctx context.Context, keep *Scope) (TreeProof, error) {
	var proof TreeProof
	seal := sha256.New()
	buf := make([]byte, 256<<10)
	var walk func(string, int) error
	walk = func(name string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if depth > 128 {
			return ErrRestricted
		}
		a, err := s.openPinned(name)
		if err != nil {
			return err
		}
		defer a.Close()
		ai, err := a.Stat()
		if err != nil {
			return err
		}
		st := ai.Sys().(*syscall.Stat_t)
		if name == "." {
			proof.Dev = st.Dev
			proof.Inode = st.Ino
		}
		if !ai.IsDir() && (!ai.Mode().IsRegular() || st.Nlink != 1) {
			return ErrRestricted
		}
		proof.Blocks += st.Blocks * 512
		changed := st.Ctim
		if name == "." {
			changed = st.Mtim
		} // staging rename changes only root ctime
		fmt.Fprintf(seal, "%q/%d/%d/%d/%d/%d/%d\n", name, st.Dev, st.Ino, ai.Size(), ai.Mode(), changed.Sec, changed.Nsec)
		var b *os.File
		var bi os.FileInfo
		if keep != nil {
			b, err = keep.openPinned(name)
			if errors.Is(err, fs.ErrNotExist) {
				return ErrDifferent
			}
			if err != nil {
				return err
			}
			defer b.Close()
			bi, err = b.Stat()
			if err != nil {
				return err
			}
			if os.SameFile(ai, bi) {
				return ErrRestricted
			}
			if ai.IsDir() != bi.IsDir() || (!ai.IsDir() && (!bi.Mode().IsRegular() || bi.Size() != ai.Size())) {
				return ErrDifferent
			}
			bst := bi.Sys().(*syscall.Stat_t)
			if name == "." {
				proof.KeepDev = bst.Dev
				proof.KeepInode = bst.Ino
			}
			fmt.Fprintf(seal, "%d/%d/%d/%d\n", bst.Dev, bst.Ino, bst.Ctim.Sec, bst.Ctim.Nsec)
		}
		if ai.IsDir() {
			dir, err := os.Open(fdPath(a))
			if err != nil {
				return err
			}
			list, err := dir.Readdirnames(-1)
			dir.Close()
			if err != nil {
				return err
			}
			sort.Strings(list)
			for _, entry := range list {
				if err = walk(path.Join(name, entry), depth+1); err != nil {
					return err
				}
			}
		} else {
			proof.Files++
			proof.Size += ai.Size()
			if keep != nil {
				hash := func(pin *os.File) ([]byte, error) {
					f, e := os.Open(fdPath(pin))
					if e != nil {
						return nil, e
					}
					defer f.Close()
					h := sha256.New()
					n, e := io.CopyBuffer(h, transferReader{ctx, f}, buf)
					if e != nil || n != ai.Size() {
						return nil, ErrTransferContent
					}
					return h.Sum(nil), nil
				}
				x, e := hash(a)
				if e != nil {
					return e
				}
				y, e := hash(b)
				if e != nil {
					return e
				}
				if !bytes.Equal(x, y) {
					return ErrDifferent
				}
				seal.Write(x)
			}
		}
		if !stablePin(a, ai) || b != nil && !stablePin(b, bi) {
			return ErrConflict
		}
		return nil
	}
	err := walk(".", 0)
	proof.Seal = fmt.Sprintf("%x", seal.Sum(nil))
	if err == nil && proof.Files == 0 {
		err = ErrRestricted
	}
	return proof, err
}
func stablePin(f *os.File, info os.FileInfo) bool {
	end, err := f.Stat()
	return err == nil && end.Sys().(*syscall.Stat_t).Ctim == info.Sys().(*syscall.Stat_t).Ctim
}

// Only a direct archive child can be retired. Never accept an arbitrary path.
// Move out of the historical namespace before the last full verification.
func StageHistory(name string, proof TreeProof) (*Scope, func(bool) error, error) {
	if !archiveName(name) {
		return nil, nil, ErrRestricted
	}
	s, err := historyRoot()
	if err != nil {
		return nil, nil, err
	}
	return s.stageHistory(name, proof)
}
func (s *Scope) stageHistory(name string, proof TreeProof) (*Scope, func(bool) error, error) {
	parent, err := s.archiveDir(path.Dir(name))
	s.Close()
	if err != nil {
		return nil, nil, err
	}
	fail := func(e error) (*Scope, func(bool) error, error) { parent.Close(); return nil, nil, e }
	leaf := path.Base(name)
	verify := func(n string) bool {
		info, e := parent.root.Lstat(n)
		if e != nil || !info.IsDir() {
			return false
		}
		st := info.Sys().(*syscall.Stat_t)
		mounted, e := hasSubMount(path.Join(parent.datasetPath, n))
		return e == nil && !mounted && st.Dev == proof.Dev && st.Ino == proof.Inode
	}
	if !verify(leaf) {
		return fail(ErrConflict)
	}
	fd := int(parent.workspaceHandle.Fd())
	stage := stagingPrefix + "duplicate-" + uuid.NewString()
	rename := func(a, b string) error { return unix.Renameat2(fd, a, fd, b, unix.RENAME_NOREPLACE) }
	if err = rename(leaf, stage); err != nil {
		return fail(err)
	}
	finish := func(remove bool) error {
		defer parent.Close()
		if !verify(stage) {
			return ErrConflict
		}
		if !remove {
			return rename(stage, leaf)
		}
		if err := parent.root.RemoveAll(stage); err != nil {
			return err
		}
		return syncDir(parent.root, ".")
	}
	opened, err := parent.archiveDir(stage)
	if err != nil {
		_ = finish(false)
		return nil, nil, err
	}
	return opened, finish, nil
}
