package filemanager

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"golang.org/x/sys/unix"
)

func ValidModelDirectory(dir string) bool {
	prefix, n, ok := strings.Cut(dir, "-")
	_, valid := instance.ModelVersionID(n)
	return ok && (prefix == "task" || prefix == "review") && valid
}

// Public versions are already bound into running containers. Pin the exact
// catalog directory and add entries without replacing the bind mount root.
func (s *Scope) PublicAppendRoot(v instance.DatasetVersion, modelDir string) (*Scope, error) {
	if s.datasetPath != path.Join(DatasetRoot(), datasetCollections, "public") {
		return nil, ErrRestricted
	}
	if modelDir != "" {
		if !ValidModelDirectory(modelDir) {
			return nil, ErrRestricted
		}
		return s.versionDirectory(".models/" + modelDir)
	}
	if v.ID == 0 || v.Visibility != instance.DatasetPublic || v.OwnerID != 0 {
		return nil, ErrRestricted
	}
	return s.OpenRegisteredVersion(v)
}

// Check every path before linking anything. Recovery accepts only links to
// this task's verified payload, never a same-size or same-name replacement.
func (dst *Scope) CheckPublicAppend(ctx context.Context, files []TransferFile, payload *os.Root) error {
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if dst.transferPath(f.Path) != nil || len(path.Base(f.Path)) > 255 {
			return ErrPath
		}
		for _, part := range strings.Split(f.Path, "/") {
			if len(part) > 255 {
				return ErrPath
			}
		}
		pin, err := dst.openPinned(f.Path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return ErrConflict
		}
		existing, err := pin.Stat()
		pin.Close()
		if err != nil || payload == nil || !existing.Mode().IsRegular() {
			return ErrConflict
		}
		src, err := payload.Lstat(f.Path)
		if err != nil || !os.SameFile(existing, src) {
			return ErrConflict
		}
	}
	return nil
}

// Resolve each parent without symlinks or mount crossings. In-place trees
// may have a different operator owner. Never chmod an existing directory.
func (dst *Scope) appendParent(name string) (*os.File, error) {
	parent, err := dst.openPinned(".")
	if err != nil {
		return nil, err
	}
	current := "."
	for _, part := range strings.Split(path.Dir(name), "/") {
		if part == "." {
			continue
		}
		current = path.Join(current, part)
		child, e := dst.openPinned(current)
		if errors.Is(e, fs.ErrNotExist) {
			e = unix.Mkdirat(int(parent.Fd()), part, 0750)
			if e == nil {
				child, e = dst.openPinned(current)
				if e == nil {
					dir, openErr := os.Open(fdPath(child))
					if openErr != nil {
						e = openErr
					} else {
						e = datasetReaderACL(dir, true)
						dir.Close()
					}
				}
			}
		}
		parent.Close()
		if e != nil {
			if child != nil {
				child.Close()
			}
			return nil, e
		}
		parent = child
	}
	return parent, nil
}

// The staging area shares the public XFS project. Linkat installs only
// complete files, never overwrites a name, and charges no second data copy.
// Keep staging until the catalog and delivery receipt commit together.
func (dst *Scope) LinkPublicAppend(ctx context.Context, payload *os.Root, files []TransferFile) (uint64, error) {
	if payload == nil || len(files) == 0 {
		return 0, ErrRestricted
	}
	if err := dst.CheckPublicAppend(ctx, files, payload); err != nil {
		return 0, err
	}
	source, err := payload.Open(".")
	if err != nil {
		return 0, err
	}
	defer source.Close()
	var disk uint64
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		info, err := payload.Lstat(f.Path)
		if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size {
			return 0, ErrTransferContent
		}
		disk += uint64(info.Sys().(*syscall.Stat_t).Blocks) * 512
		parent, err := dst.appendParent(f.Path)
		if err != nil {
			return 0, err
		}
		err = unix.Linkat(int(source.Fd()), f.Path, int(parent.Fd()), path.Base(f.Path), 0)
		parent.Close()
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return 0, err
		}
		pin, err := dst.openPinned(f.Path)
		if err != nil {
			return 0, err
		}
		installed, err := pin.Stat()
		pin.Close()
		if err != nil || !os.SameFile(info, installed) {
			return 0, ErrConflict
		}
	}
	return disk, syncDir(dst.root, ".")
}
