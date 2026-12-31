package filemanager

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
	"io"
	"io/fs"
	"os"
	"path"
	"syscall"
)

// Both paths come from pinned server-owned collections, never a request path.
func (s *Scope) moveNames(v instance.DatasetVersion) (string, string, error) {
	if _, err := uuid.Parse(v.StorageToken); err != nil || v.ID == 0 || s.datasetPath == "" {
		return "", "", ErrRestricted
	}
	name := DatasetVersionDirectory(v.ID)
	if v.InPlacePath != "" {
		var err error
		name, err = s.registeredName(v)
		if err != nil {
			return "", "", err
		}
	}
	return name, stagingPrefix + "storage-" + v.StorageToken, nil
}

func (s *Scope) moveInode(name string) (uint64, error) {
	f, err := s.openPinned(name)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.IsDir() {
		return 0, ErrRestricted
	}
	return info.Sys().(*syscall.Stat_t).Ino, nil
}

// A uniquely named, unlisted destination is synced and read back before it
// can be renamed. Stream operator inventories instead of loading millions of rows.
func (s *Scope) StageStorage(ctx context.Context, source *Scope, v instance.DatasetVersion) (uint64, uint64, error) {
	name, tmp, err := s.moveNames(v)
	if err != nil {
		return 0, 0, err
	}
	if v.InPlacePath == "" {
		store, e := s.versions(true)
		if e != nil {
			return 0, 0, e
		}
		store.Close()
	}
	if _, e := s.root.Lstat(name); !errors.Is(e, fs.ErrNotExist) {
		return 0, 0, ErrExists
	}
	src, err := source.OpenRegisteredVersion(v)
	if err != nil {
		return 0, 0, err
	}
	defer src.Close()
	from, err := src.moveInode(".")
	if err != nil {
		return 0, 0, err
	}
	if err = s.root.Mkdir(tmp, 0700); err != nil {
		return 0, 0, err
	}
	dst, err := s.versionDirectory(tmp)
	if err != nil {
		return 0, 0, err
	}
	defer dst.Close()
	to, err := dst.moveInode(".")
	if err != nil {
		return 0, 0, err
	}
	if err = copyStorage(ctx, src, dst, v); err != nil {
		return 0, 0, err
	}
	return from, to, syncDir(s.root, ".")
}

func copyStorage(ctx context.Context, src, dst *Scope, v instance.DatasetVersion) error {
	expected := map[string]instance.DatasetFile{}
	for _, f := range v.Manifest {
		expected[f.Path] = f
	}
	if v.FileCount <= 0 || v.InPlacePath == "" && len(expected) != v.FileCount {
		return ErrTransferContent
	}
	count, total := 0, int64(0)
	buf := make([]byte, 256<<10)
	var walk func(string) error
	walk = func(name string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if name != "." && src.transferPath(name) != nil {
			return ErrRestricted
		}
		pin, err := src.openPinned(name)
		if err != nil {
			return err
		}
		defer pin.Close()
		info, err := pin.Stat()
		if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
			return ErrRestricted
		}
		stat := info.Sys().(*syscall.Stat_t)
		if v.InPlacePath == "" && int(stat.Uid) != os.Geteuid() || info.Mode().IsRegular() && stat.Nlink != 1 {
			return ErrRestricted
		}
		f, err := os.Open(fdPath(pin))
		if err != nil {
			return err
		}
		defer f.Close()
		if info.IsDir() {
			if name != "." {
				if err = dst.root.Mkdir(name, 0700); err != nil {
					return err
				}
			}
			for {
				names, e := f.Readdirnames(128)
				if errors.Is(e, io.EOF) {
					break
				}
				if e != nil {
					return e
				}
				for _, child := range names {
					if err = walk(path.Join(name, child)); err != nil {
						return err
					}
				}
			}
			dir, e := dst.root.Open(name)
			if e != nil {
				return e
			}
			defer dir.Close()
			if e = datasetReaderACL(dir, true); e != nil {
				return e
			}
			return dir.Sync()
		}
		if info.Size() > v.Size-total || count >= v.FileCount {
			return ErrTransferContent
		}
		out, err := dst.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		defer out.Close()
		digest := sha256.New()
		n, err := io.CopyBuffer(io.MultiWriter(PublicationWriter(ctx, out), digest), transferReader{ctx, f}, buf)
		if err != nil || n != info.Size() {
			return ErrTransferContent
		}
		if want, ok := expected[name]; v.InPlacePath == "" && (!ok || want.Size != n || want.SHA256 != hex.EncodeToString(digest.Sum(nil))) {
			return ErrTransferContent
		}
		if err = datasetReaderACL(out, false); err != nil {
			return err
		}
		if err = out.Sync(); err != nil {
			return err
		}
		check := sha256.New()
		if _, err = out.Seek(0, 0); err != nil {
			return err
		}
		if _, err = io.CopyBuffer(check, transferReader{ctx, out}, buf); err != nil || !bytes.Equal(check.Sum(nil), digest.Sum(nil)) {
			return ErrTransferContent
		}
		count++
		total += n
		return nil
	}
	if err := walk("."); err != nil {
		return err
	}
	if count != v.FileCount || total != v.Size {
		return ErrTransferContent
	}
	return nil
}

func (s *Scope) InstallStorage(src *Scope, v instance.DatasetVersion) error {
	name, tmp, err := s.moveNames(v)
	if err != nil {
		return err
	}
	if ino, e := src.moveInode(name); e != nil || ino != v.StorageSource {
		return ErrConflict
	}
	if ino, e := s.moveInode(tmp); e != nil || ino != v.StorageDest {
		return ErrConflict
	}
	fd := int(s.workspaceHandle.Fd())
	if err = unix.Renameat2(fd, tmp, fd, name, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	if err = syncDir(s.root, path.Dir(name)); err != nil {
		return err
	}
	return syncDir(s.root, ".")
}

func StorageInstalled(v instance.DatasetVersion) bool {
	s, e := OpenDatasetStorage(v.Visibility, v.OwnerID, false, v.Storage)
	if e != nil {
		return false
	}
	defer s.Close()
	name, _, e := s.moveNames(v)
	if e != nil {
		return false
	}
	ino, e := s.moveInode(name)
	return e == nil && ino != 0 && ino == v.StorageDest
}

// A crash before the catalog switch can only discard the new inode. After
// the switch, only the old inode may be reclaimed. Never unlink a replacement.
func (s *Scope) ReclaimStorage(v instance.DatasetVersion, old bool) error {
	name, tmp, err := s.moveNames(v)
	if err != nil {
		return err
	}
	want := v.StorageDest
	if old {
		want = v.StorageSource
	}
	if want != 0 {
		ino, e := s.moveInode(name)
		if e == nil {
			if ino != want {
				return ErrConflict
			}
			fd := int(s.workspaceHandle.Fd())
			if e = unix.Renameat2(fd, name, fd, tmp, unix.RENAME_NOREPLACE); e != nil {
				return e
			}
			if e = syncDir(s.root, path.Dir(name)); e != nil {
				return e
			}
		} else if !errors.Is(e, fs.ErrNotExist) {
			return e
		}
	}
	ino, e := s.moveInode(tmp)
	if errors.Is(e, fs.ErrNotExist) {
		return nil
	}
	if e != nil || want != 0 && want != ino {
		return ErrConflict
	}
	if mounted, e := hasSubMount(path.Join(s.datasetPath, tmp)); e != nil || mounted {
		return ErrRestricted
	}
	if err = s.root.RemoveAll(tmp); err != nil {
		return err
	}
	return syncDir(s.root, ".")
}
