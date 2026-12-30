package filemanager

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"golang.org/x/sys/unix"
)

// StageLibraryBase creates independent files in the private transfer stage.
// Retry replaces only inherited stage entries, never the approved uploads or
// original files. VerifyTransfer checks the entire resulting tree afterwards.
func (s *Scope) StageLibraryBase(ctx context.Context, t TransferSpec, base string, first int) error {
	source := TransferSpec{Library: true, Destination: base}
	if !t.Library || !t.Folder || t.Extract || first <= 0 || first >= len(t.Files) ||
		!strings.HasPrefix(s.datasetPath, "/") || path.Dir(base) != path.Dir(t.Destination) ||
		base == t.Destination || s.checkTransferDestination(source) != nil || s.checkTransferDestination(t) != nil {
		return ErrRestricted
	}
	stage, err := s.transferStage(t, true)
	if err != nil {
		return err
	}
	defer stage.Close()
	if err = stage.Remove("verified"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for i := first; i < len(t.Files); i++ {
		if err = ctx.Err(); err != nil {
			return err
		}
		name, err := s.transferInput(t, i)
		if err != nil {
			return err
		}
		if err = stage.MkdirAll(path.Dir(name), 0700); err != nil {
			return err
		}
		if err = stage.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err = s.copyBaseFile(ctx, stage, base, name, t.Files[i]); err != nil {
			return err
		}
	}
	return nil
}

func (s *Scope) copyBaseFile(ctx context.Context, stage *os.Root, base, name string, want TransferFile) error {
	pin, err := s.openPinned(base + "/" + want.Path)
	if err != nil {
		return err
	}
	defer pin.Close()
	info, err := pin.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != want.Size {
		return ErrTransferContent
	}
	src, err := os.Open(fdPath(pin))
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := stage.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err = unix.IoctlFileClone(int(out.Fd()), int(src.Fd())); err != nil {
		_, err = io.CopyN(out, transferReader{ctx, src}, want.Size)
	}
	return errors.Join(err, out.Close())
}
