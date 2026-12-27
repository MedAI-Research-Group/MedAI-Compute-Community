package filemanager

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

const stagingPrefix = ".medai-file-"

var mutation sync.Mutex
var errSelfMove = errors.New("不能将目录移入自身的子目录")

type directory struct {
	handle *os.File
	root   *os.Root
	name   string
}

func (d *directory) close() {
	d.root.Close()
	d.handle.Close()
}

func (s *Scope) writableDirectory(name string) (*directory, error) {
	target, expected, err := s.resolve(name)
	if err != nil {
		return nil, err
	}
	handle, info, err := s.pin(target, expected)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || !canWrite(handle, true) {
		handle.Close()
		if !info.IsDir() {
			return nil, unix.ENOTDIR
		}
		return nil, fs.ErrPermission
	}
	root, err := os.OpenRoot(fdPath(handle))
	if err != nil {
		handle.Close()
		return nil, err
	}
	return &directory{handle: handle, root: root, name: target}, nil
}

func (s *Scope) parent(name string) (*directory, string, error) {
	if name == "." {
		return nil, "", ErrRoot
	}
	if err := s.allowed(name); err != nil {
		return nil, "", err
	}
	dir, err := s.writableDirectory(path.Dir(name))
	if err != nil {
		return nil, "", err
	}
	leaf := path.Base(name)
	if err := s.allowed(path.Join(dir.name, leaf)); err != nil {
		dir.close()
		return nil, "", err
	}
	return dir, leaf, nil
}

func noReplace(source *directory, name string, destination *directory, target string) error {
	err := unix.Renameat2(int(source.handle.Fd()), name, int(destination.handle.Fd()), target, unix.RENAME_NOREPLACE)
	if errors.Is(err, fs.ErrExist) {
		return ErrExists
	}
	return err
}

func stageFile(dir *directory, write func(*os.File) error) (string, error) {
	name := stagingPrefix + uuid.NewString()
	file, err := dir.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	err = write(file)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = dir.root.Remove(name)
		return "", err
	}
	return name, nil
}

func (s *Scope) Create(name string, mkdir bool) error {
	name, err := s.normalize(name)
	if err != nil {
		return err
	}
	mutation.Lock()
	defer mutation.Unlock()
	dir, leaf, err := s.parent(name)
	if err != nil {
		return err
	}
	defer dir.close()
	dirMode, fileMode := os.FileMode(0755), os.FileMode(0644)
	if s.datasetPath != "" {
		dirMode, fileMode = 0770, 0660
	}
	if s.runtimeID != 0 {
		dirMode, fileMode = 0700, 0600
	}
	if mkdir {
		err = dir.root.Mkdir(leaf, dirMode)
		if err == nil && s.runtimeID != 0 {
			if err = ownDirectory(dir.root, leaf, s.runtimeID); err != nil {
				_ = dir.root.Remove(leaf)
			}
		}
	} else {
		file, openErr := dir.root.OpenFile(leaf, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, fileMode)
		err = openErr
		if file != nil {
			if s.runtimeID != 0 {
				err = file.Chown(s.runtimeID, s.runtimeID)
			}
			err = errors.Join(err, file.Close())
			if err != nil {
				_ = dir.root.Remove(leaf)
			}
		}
	}
	return err
}

func (s *Scope) Save(name, text string, expectedModTime *time.Time) (Entry, error) {
	if len(text) > TextLimit || !isText([]byte(text)) {
		return Entry{}, ErrTextLimit
	}
	name, err := s.normalize(name)
	if err != nil {
		return Entry{}, err
	}
	mutation.Lock()
	defer mutation.Unlock()
	target, expected, err := s.resolve(name)
	if err != nil {
		return Entry{}, err
	}
	handle, info, err := s.pin(target, expected)
	if err != nil {
		return Entry{}, err
	}
	defer handle.Close()
	if !info.Mode().IsRegular() {
		return Entry{}, ErrNotFile
	}
	if !canWrite(handle, false) {
		return Entry{}, fs.ErrPermission
	}
	if expectedModTime != nil && !expectedModTime.Equal(info.ModTime()) {
		return Entry{}, ErrConflict
	}
	if info.Size() > TextLimit {
		return Entry{}, ErrTextLimit
	}
	existing, err := os.Open(fdPath(handle))
	if err != nil {
		return Entry{}, err
	}
	data, err := readAt(existing, 0, TextLimit+1)
	existing.Close()
	if err != nil {
		return Entry{}, err
	}
	if len(data) > TextLimit || !isText(data) {
		return Entry{}, ErrTextLimit
	}

	dir, leaf, err := s.parent(target)
	if err != nil {
		return Entry{}, err
	}
	defer dir.close()
	stage, err := stageFile(dir, func(file *os.File) error {
		owner := info.Sys().(*syscall.Stat_t)
		temporary, err := file.Stat()
		if err != nil {
			return err
		}
		currentOwner := temporary.Sys().(*syscall.Stat_t)
		if s.runtimeID != 0 {
			if int(owner.Uid) != s.runtimeID || int(owner.Gid) != s.runtimeID {
				return ErrRestricted
			}
		}
		if s.datasetPath == "" && (owner.Uid != currentOwner.Uid || owner.Gid != currentOwner.Gid) {
			if err := file.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
				return err
			}
		}
		if err := file.Chmod(info.Mode().Perm()); err != nil {
			return err
		}
		_, err = io.WriteString(file, text)
		return err
	})
	if err != nil {
		return Entry{}, err
	}
	defer dir.root.Remove(stage)
	current, err := dir.root.Lstat(leaf)
	if err != nil || !os.SameFile(info, current) || !info.ModTime().Equal(current.ModTime()) {
		return Entry{}, ErrConflict
	}
	if err := dir.root.Rename(stage, leaf); err != nil {
		return Entry{}, err
	}
	updated, err := dir.root.Lstat(leaf)
	if err != nil {
		return Entry{}, err
	}
	return s.entry(name, updated), nil
}

func (s *Scope) Upload(parent, filename string, write func(io.Writer) error) (Entry, error) {
	name, err := s.normalize(parent)
	if err != nil {
		return Entry{}, err
	}
	filename, err = UploadName(filename)
	if err != nil {
		return Entry{}, err
	}
	target := path.Join(name, filename)
	if err := s.allowed(target); err != nil {
		return Entry{}, err
	}
	dir, err := s.writableDirectory(name)
	if err != nil {
		return Entry{}, err
	}
	defer dir.close()
	if err := s.allowed(path.Join(dir.name, filename)); err != nil {
		return Entry{}, err
	}
	if _, err := dir.root.Lstat(filename); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			err = ErrExists
		}
		return Entry{}, err
	}
	stage, err := stageFile(dir, func(file *os.File) error {
		if err := write(file); err != nil {
			return err
		}
		if s.runtimeID != 0 {
			return file.Chown(s.runtimeID, s.runtimeID)
		}
		if s.datasetPath != "" {
			return file.Chmod(0660)
		}
		return nil
	})
	if err != nil {
		return Entry{}, err
	}
	defer dir.root.Remove(stage)
	info, err := dir.root.Lstat(stage)
	if err != nil {
		return Entry{}, err
	}
	mutation.Lock()
	defer mutation.Unlock()
	// A long upload may outlive a rename of its destination. Only publish
	// if this is still the same directory at the requested path.
	handle, current, err := s.resolvePinned(name)
	if err != nil {
		return Entry{}, err
	}
	handle.Close()
	original, err := dir.handle.Stat()
	if err != nil || !os.SameFile(original, current) {
		return Entry{}, ErrConflict
	}
	if err := noReplace(dir, stage, dir, filename); err != nil {
		return Entry{}, err
	}
	return s.entry(target, info), nil
}

func (s *Scope) Rename(name, target string) error {
	name, err := s.normalize(name)
	if err != nil {
		return err
	}
	target, err = s.normalize(target)
	if err != nil {
		return err
	}
	mutation.Lock()
	defer mutation.Unlock()
	source, leaf, err := s.parent(name)
	if err != nil {
		return err
	}
	defer source.close()
	info, err := s.mutationSource(source, leaf)
	if err != nil {
		return err
	}
	sourceName := path.Join(source.name, leaf)
	if info.IsDir() && strings.HasPrefix(target, sourceName+"/") {
		return errSelfMove
	}
	destination, newLeaf, err := s.parent(target)
	if err != nil {
		return err
	}
	defer destination.close()
	if info.IsDir() && (destination.name == sourceName || strings.HasPrefix(destination.name, sourceName+"/")) {
		return errSelfMove
	}
	return noReplace(source, leaf, destination, newLeaf)
}

func (s *Scope) Delete(name string) error {
	name, err := s.normalize(name)
	if err != nil {
		return err
	}
	mutation.Lock()
	defer mutation.Unlock()
	dir, leaf, err := s.parent(name)
	if err != nil {
		return err
	}
	defer dir.close()
	info, err := s.mutationSource(dir, leaf)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return dir.root.Remove(leaf)
	}
	return dir.root.RemoveAll(leaf)
}

func (s *Scope) mutationSource(dir *directory, leaf string) (fs.FileInfo, error) {
	name := path.Join(dir.name, leaf)
	handle, _, err := s.resolvePinned(name)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	info, err := dir.root.Lstat(leaf)
	if err != nil {
		return nil, err
	}
	if info.IsDir() && s.checkDirectoryMutation != nil {
		base := s.root.Name()
		if s.datasetPath != "" {
			base = s.datasetPath
		}
		absolute := filepath.Join(base, filepath.FromSlash(name))
		if err := s.checkDirectoryMutation(absolute); err != nil {
			return nil, err
		}
	}
	if s.host && info.IsDir() {
		parentMount, err := mountID(dir.handle)
		if err != nil {
			return nil, err
		}
		root, err := os.OpenRoot(fdPath(handle))
		if err != nil {
			return nil, err
		}
		defer root.Close()
		err = fs.WalkDir(root.FS(), ".", func(entry string, row fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := s.allowed(path.Join(name, entry)); err != nil {
				return err
			}
			if row.IsDir() {
				file, err := root.OpenFile(entry, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
				if err != nil {
					return err
				}
				defer file.Close()
				id, err := mountID(file)
				if err != nil {
					return err
				}
				if id != parentMount {
					return ErrRestricted
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	} else if (s.datasetPath != "" || s.sameMount) && info.IsDir() {
		parentMount, err := mountID(dir.handle)
		if err != nil {
			return nil, err
		}
		targetMount, err := mountID(handle)
		if err != nil {
			return nil, err
		}
		if targetMount != parentMount {
			return nil, ErrRestricted
		}
		rootPath := s.datasetPath
		if s.sameMount {
			rootPath, err = filepath.EvalSymlinks(s.root.Name())
			if err != nil {
				return nil, err
			}
		}
		targetAbs := filepath.Join(rootPath, filepath.FromSlash(name))
		mounted, err := hasSubMount(targetAbs)
		if err != nil {
			return nil, err
		}
		if mounted {
			return nil, ErrRestricted
		}
	}
	return info, nil
}

var mountInfoEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, "\\")

func hasSubMount(target string) (bool, error) {
	file, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return false, err
	}
	defer file.Close()
	clean := filepath.Clean(target)
	prefix := clean + "/"
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		before, _, found := strings.Cut(scanner.Text(), " - ")
		if !found {
			continue
		}
		left := strings.Fields(before)
		if len(left) < 5 {
			continue
		}
		mp := mountInfoEscapes.Replace(left[4])
		if mp == clean || strings.HasPrefix(mp, prefix) {
			return true, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return false, err
	}
	return false, nil
}

func mountID(file *os.File) (uint64, error) {
	var stat unix.Statx_t
	if err := unix.Statx(int(file.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &stat); err != nil {
		return 0, err
	}
	if stat.Mask&unix.STATX_MNT_ID == 0 {
		return 0, ErrRestricted
	}
	return stat.Mnt_id, nil
}

func IsUserError(err error) bool {
	for _, expected := range []error{ErrPath, ErrRestricted, ErrSymlink, ErrRoot, ErrExists, ErrNotFile, ErrPreview, ErrTextLimit, ErrUploadLimit, ErrDatasetInUse, errSelfMove} {
		if errors.Is(err, expected) {
			return true
		}
	}
	return false
}
