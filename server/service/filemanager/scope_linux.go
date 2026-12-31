package filemanager

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

var (
	ErrPath         = errors.New("路径无效")
	ErrRestricted   = errors.New("禁止访问受保护的路径")
	ErrSymlink      = errors.New("软链接指向工作区外或无效目标")
	ErrRoot         = errors.New("不能操作根目录")
	ErrExists       = errors.New("目标已经存在，不能覆盖")
	ErrNotFile      = errors.New("只支持预览和编辑普通文件")
	ErrDatasetInUse = errors.New("目录包含实例正在引用的数据集，不能移动或删除")
)

type Scope struct {
	runtimeID              int
	root                   *os.Root
	workspaceHandle        *os.File
	host                   bool
	datasetPath            string
	registeredRoots        map[string]bool
	sameMount              bool
	protected              []string
	protectedTrees         []string
	devFS                  uint64
	checkDirectoryMutation func(string) error
}

// CheckDirectoryMutation sets a guard that runs under the file mutation lock.
func (s *Scope) CheckDirectoryMutation(check func(string) error) {
	s.checkDirectoryMutation = check
}

func OpenWorkspace(dir string) (*Scope, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, ErrSymlink
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, ErrSymlink
	}
	return &Scope{root: root}, nil
}

func OpenHost(protected ...string) (*Scope, error) {
	root, err := os.OpenRoot("/")
	if err != nil {
		return nil, err
	}
	s := &Scope{root: root, host: true}
	s.protectedTrees = append(s.protectedTrees, SSDRoot, DatasetHistory)
	if datasets := DatasetRoot(); filepath.IsAbs(datasets) && datasets != "/" {
		collection := filepath.Join(datasets, datasetCollections)
		s.protectedTrees = append(s.protectedTrees, collection)
		if resolved, err := filepath.EvalSymlinks(collection); err == nil && resolved != collection {
			s.protectedTrees = append(s.protectedTrees, resolved)
		}
	}
	for _, name := range protected {
		if name != "" {
			if absolute, err := filepath.Abs(name); err == nil {
				s.protected = append(s.protected, absolute)
				if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
					s.protected = append(s.protected, resolved)
				}
			}
		}
	}
	var stat unix.Stat_t
	if unix.Stat("/dev", &stat) == nil {
		s.devFS = stat.Dev
	}
	return s, nil
}

func (s *Scope) Close() error {
	err := s.root.Close()
	if s.workspaceHandle != nil {
		err = errors.Join(err, s.workspaceHandle.Close())
	}
	return err
}

func (s *Scope) external(name string) string {
	if s.host {
		return path.Join("/", name)
	}
	if name == "." {
		return ""
	}
	return name
}

func (s *Scope) normalize(name string) (string, error) {
	if s.host {
		if name == "" {
			return ".", nil
		}
		if !strings.HasPrefix(name, "/") {
			return "", ErrPath
		}
		name = strings.TrimLeft(name, "/")
	} else if strings.HasPrefix(name, "/") {
		return "", ErrPath
	}

	if strings.ContainsAny(name, "\\\x00") {
		return "", ErrPath
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." || drivePath(part) {
			return "", ErrPath
		}
	}
	return path.Clean(name), nil
}

func drivePath(part string) bool {
	if len(part) < 2 || part[1] != ':' {
		return false
	}
	return ('a' <= part[0] && part[0] <= 'z') || ('A' <= part[0] && part[0] <= 'Z')
}

func (s *Scope) allowed(name string) error {
	if len(s.registeredRoots) > 0 {
		if top, _, _ := strings.Cut(name, "/"); s.registeredRoots[top] {
			return ErrRestricted
		}
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, stagingPrefix) {
			return ErrRestricted
		}
	}
	if s.datasetPath != "" && name != "." {
		for _, part := range strings.Split(name, "/") {
			if strings.HasPrefix(part, ".") {
				return ErrRestricted
			}
		}
	}
	if !s.host || name == "." {
		return nil
	}
	top, _, _ := strings.Cut(name, "/")
	switch top {
	case "proc", "sys", "dev":
		return ErrRestricted
	}
	base := strings.ToLower(path.Base(name))
	switch base {
	case ".ssh", ".gnupg", ".aws", "config.yaml", "config.yml", "jumpbox_host_key", "jumpbox-host-key", "authorized_keys", "shadow", "gshadow", "htpasswd", ".htpasswd":
		return ErrRestricted
	}
	if strings.HasPrefix(base, ".env.") || strings.HasPrefix(base, "id_") && !strings.HasSuffix(base, ".pub") ||
		strings.HasPrefix(base, "ssh_host_") && !strings.HasSuffix(base, ".pub") {
		return ErrRestricted
	}
	for _, suffix := range []string{".db", ".db-wal", ".db-shm", ".db-journal", ".sqlite", ".sqlite3", ".sqlite-wal", ".sqlite-shm", ".sqlite3-wal", ".sqlite3-shm", ".env", ".key", ".pem", ".p12", ".pfx"} {
		if strings.HasSuffix(base, suffix) {
			return ErrRestricted
		}
	}
	absolute := s.external(name)
	for _, protected := range s.protected {
		if absolute == protected {
			return ErrRestricted
		}
	}
	for _, tree := range s.protectedTrees {
		if absolute == tree || strings.HasPrefix(absolute, tree+"/") {
			return ErrRestricted
		}
	}
	return nil
}

// resolve checks each link target and every path component before use.
// The subsequent open pins the resolved path with no symlink traversal.
func (s *Scope) resolve(name string) (string, fs.FileInfo, error) {
	pending := strings.Split(name, "/")
	var stack []string
	links := 0
	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if len(stack) == 0 {
				return "", nil, ErrSymlink
			}
			stack = stack[:len(stack)-1]
			continue
		}
		if drivePath(part) || strings.ContainsAny(part, "\\\x00") {
			return "", nil, ErrPath
		}
		stack = append(stack, part)
		current := strings.Join(stack, "/")
		if err := s.allowed(current); err != nil {
			return "", nil, err
		}
		info, err := s.root.Lstat(current)
		if err != nil {
			return "", nil, err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			if len(pending) > 0 && !info.IsDir() {
				return "", nil, unix.ENOTDIR
			}
			continue
		}
		if s.datasetPath != "" {
			return "", nil, ErrSymlink
		}
		links++
		if links > 40 {
			return "", nil, ErrSymlink
		}
		target, err := s.root.Readlink(current)
		if err != nil {
			return "", nil, err
		}
		stack = stack[:len(stack)-1]
		if strings.HasPrefix(target, "/") {
			if !s.host {
				return "", nil, ErrSymlink
			}
			stack = nil
		}
		pending = append(strings.Split(target, "/"), pending...)
	}
	canonical := path.Join(stack...)
	if canonical == "" {
		canonical = "."
	}
	info, err := s.root.Lstat(canonical)
	return canonical, info, err
}

func fdPath(file *os.File) string {
	return fmt.Sprintf("/proc/self/fd/%d", file.Fd())
}

func (s *Scope) openPinned(name string) (*os.File, error) {
	base, err := s.root.OpenFile(".", unix.O_PATH|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	resolve := uint64(unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS)
	if s.datasetPath != "" || s.sameMount {
		resolve |= unix.RESOLVE_NO_XDEV
	}
	fd, err := unix.Openat2(int(base.Fd()), name, &unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_CLOEXEC,
		Resolve: resolve,
	})
	if err != nil {
		if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EXDEV) {
			return nil, ErrSymlink
		}
		return nil, err
	}
	// openat2 already resolved the path. The descriptor label must not be
	// reused as a host pathname or disclose the requested workspace path.
	file := os.NewFile(uintptr(fd), "pinned workspace entry")
	if s.host {
		if err := s.checkFilesystem(file); err != nil {
			file.Close()
			return nil, err
		}
	}
	return file, nil
}

func (s *Scope) checkFilesystem(file *os.File) error {
	var fsStat unix.Statfs_t
	var stat unix.Stat_t
	if err := unix.Fstatfs(int(file.Fd()), &fsStat); err != nil {
		return err
	}
	switch fsStat.Type {
	case unix.PROC_SUPER_MAGIC, unix.SYSFS_MAGIC, unix.DEVPTS_SUPER_MAGIC, unix.CGROUP_SUPER_MAGIC, unix.CGROUP2_SUPER_MAGIC:
		return ErrRestricted
	}
	if err := unix.Fstat(int(file.Fd()), &stat); err != nil {
		return err
	}
	if s.devFS != 0 && stat.Dev == s.devFS {
		return ErrRestricted
	}
	return nil
}

func (s *Scope) resolvePinned(name string) (*os.File, fs.FileInfo, error) {
	target, expected, err := s.resolve(name)
	if err != nil {
		return nil, nil, err
	}
	return s.pin(target, expected)
}

func (s *Scope) pin(target string, expected fs.FileInfo) (*os.File, fs.FileInfo, error) {
	file, err := s.openPinned(target)
	if err != nil {
		return nil, nil, err
	}
	actual, err := file.Stat()
	if err != nil || !os.SameFile(expected, actual) {
		file.Close()
		return nil, nil, ErrPath
	}
	return file, actual, nil
}

func canWrite(file *os.File, directory bool) bool {
	mode := uint32(unix.W_OK)
	if directory {
		mode |= unix.X_OK
	}
	return canAccess(file, mode)
}

func canAccess(file *os.File, mode uint32) bool {
	return unix.Faccessat(unix.AT_FDCWD, fdPath(file), mode, unix.AT_EACCESS) == nil
}
