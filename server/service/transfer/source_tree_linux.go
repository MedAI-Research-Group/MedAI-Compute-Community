package transfer

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"golang.org/x/sys/unix"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
)

type Entry struct {
	Name  string `json:"name"`
	IsDir bool   `json:"isDir"`
	Size  int64  `json:"size"`
}

type sourceTree struct {
	workspace *filemanager.Scope
	local     *os.File
	remote    *remoteSource
	root      string
	prefix    string
	hashes    map[string]string
}

func (s *sourceTree) Close() {
	switch {
	case s.workspace != nil:
		s.workspace.Close()
	case s.local != nil:
		s.local.Close()
	case s.remote != nil:
		s.remote.Close()
	}
}

func registeredSource(ctx context.Context, p sourceProfile, prefix string) (*sourceTree, error) {
	if p.Source == "server" {
		fd, err := unix.Openat2(unix.AT_FDCWD, path.Join(p.Root, prefix), &unix.OpenHow{
			Flags: unix.O_DIRECTORY | unix.O_PATH | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS})
		if err != nil {
			return nil, errSource
		}
		return &sourceTree{local: os.NewFile(uintptr(fd), "source")}, nil
	}
	raw, err := protectedSourceFile(p.Manifest, 16<<20)
	var hashes map[string]string
	if err != nil || json.Unmarshal(raw, &hashes) != nil || hashes == nil {
		return nil, errProfile
	}
	for name, h := range hashes {
		if name == "" || !sourcePathOK(name) || len(h) != 64 || strings.ToLower(h) != h {
			return nil, errProfile
		}
		if _, err := hex.DecodeString(h); err != nil {
			return nil, errProfile
		}
	}
	remote, err := connectSource(ctx, p)
	if err != nil {
		return nil, err
	}
	return &sourceTree{remote: remote, root: path.Join(p.Root, prefix), prefix: prefix, hashes: hashes}, nil
}

func resolveSource(ctx context.Context, owner uint, r Request) (*sourceTree, error) {
	if !sourceAccount(ctx, owner) || !sourcePathOK(r.SourcePath) || r.SourceID == 0 || r.Run != "" || r.Digest != "" || r.IndexHash != "" {
		return nil, errSource
	}
	switch r.Source {
	case "workspace":
		scope, err := instance.OpenWorkDirectory(ctx, r.SourceID, owner, false)
		if err != nil {
			return nil, errSource
		}
		return &sourceTree{workspace: scope}, nil
	case "server", "remote":
		var g Grant
		if global.GVA_DB.WithContext(ctx).Where("owner_id = ? AND source = ?", owner, r.Source).First(&g, r.SourceID).Error != nil || g.Binding == "" {
			return nil, errSource
		}
		p, _, err := profileFor(g)
		if err != nil {
			return nil, err
		}
		return registeredSource(ctx, p, g.Path)
	}
	return nil, errSource
}

func (s *sourceTree) localFile(name string, flags uint64) (*os.File, error) {
	if name == "" {
		name = "."
	}
	if flags&unix.O_PATH == 0 {
		flags |= unix.O_NONBLOCK
	}
	fd, err := unix.Openat2(int(s.local.Fd()), name, &unix.OpenHow{
		Flags:   flags | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV})
	if err != nil {
		return nil, errSource
	}
	return os.NewFile(uintptr(fd), "source"), nil
}

func (s *sourceTree) stat(name string) (fs.FileInfo, error) {
	if !sourcePathOK(name) {
		return nil, errSource
	}
	if s.workspace != nil {
		return s.workspace.Stat(name)
	}
	if s.remote != nil {
		return s.remote.stat(path.Join(s.root, name))
	}
	f, err := s.localFile(name, unix.O_PATH)
	if err != nil {
		return nil, errSource
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		return nil, errSource
	}
	return info, nil
}

func (s *sourceTree) open(name string, offset int64) (io.ReadCloser, error) {
	if s.remote != nil {
		return s.remote.open(path.Join(s.root, name), offset)
	}
	var f *os.File
	var err error
	if s.workspace != nil {
		f, _, err = s.workspace.Raw(name)
	} else {
		f, err = s.localFile(name, unix.O_RDONLY|unix.O_NOCTTY)
	}
	if err != nil {
		return nil, errSource
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || offset < 0 || offset > info.Size() {
		f.Close()
		return nil, errSource
	}
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		f.Close()
		return nil, errSource
	}
	return f, nil
}

const sourceLimit = 100000

func (s *sourceTree) list(ctx context.Context, name string, strict bool) ([]Entry, error) {
	names := []string{}
	switch {
	case s.workspace != nil:
		rows, err := s.workspace.List(name, true, false)
		if err != nil {
			return nil, errSource
		}
		for _, row := range rows.Entries {
			names = append(names, row.Name)
		}
	case s.remote != nil:
		rows, err := s.remote.client.ReadDirContext(ctx, path.Join(s.root, name))
		if err != nil {
			return nil, errSource
		}
		for _, row := range rows {
			names = append(names, row.Name())
		}
	default:
		d, err := s.localFile(name, unix.O_RDONLY|unix.O_DIRECTORY)
		if err != nil {
			return nil, errSource
		}
		defer d.Close()
		names, err = d.Readdirnames(sourceLimit + 1)
		if err != nil && err != io.EOF {
			return nil, errSource
		}
	}
	if len(names) > sourceLimit {
		return nil, errSource
	}
	result := []Entry{}
	for _, base := range names {
		if ctx.Err() != nil {
			return nil, errSource
		}
		if base == "" || !sourcePathOK(base) || path.Base(base) != base {
			if strict {
				return nil, errSource
			}
			continue
		}
		child := path.Join(name, base)
		info, err := s.stat(child)
		if err != nil {
			if strict {
				return nil, errSource
			}
			continue
		}
		if s.remote != nil && !info.IsDir() && s.hashes[path.Join(s.prefix, child)] == "" {
			if strict {
				return nil, errSource
			}
			continue
		}
		result = append(result, Entry{Name: base, IsDir: info.IsDir(), Size: info.Size()})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}
func Browse(ctx context.Context, owner uint, r Request) ([]Entry, error) {
	s, err := resolveSource(ctx, owner, r)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	info, err := s.stat(r.SourcePath)
	if err != nil || !info.IsDir() {
		return nil, errSource
	}
	return s.list(ctx, r.SourcePath, false)
}
