package filemanager

import (
	"errors"
	"io/fs"
	"os"

	"github.com/google/uuid"
)

// Stat returns only metadata for a pinned object inside the scope.
func (s *Scope) Stat(name string) (fs.FileInfo, error) {
	name, err := s.normalize(name)
	if err != nil {
		return nil, err
	}
	file, info, err := s.resolvePinned(name)
	if err != nil {
		return nil, err
	}
	file.Close()
	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil, ErrRestricted
	}
	return info, nil
}

// PendingUpload stages random-access writes in the destination project.
// Finish must be called once, including after a transport or write failure.
type PendingUpload struct {
	dir         *directory
	file        *os.File
	stage, leaf string
	original    fs.FileInfo
}

func (s *Scope) BeginUpload(name string, exclusive bool) (*PendingUpload, error) {
	if err := s.checkTransferDestination(TransferSpec{Destination: name}); err != nil {
		return nil, err
	}
	name, err := s.normalize(name)
	if err != nil {
		return nil, err
	}
	dir, leaf, err := s.parent(name)
	if err != nil {
		return nil, err
	}
	previous, err := dir.root.Lstat(leaf)
	if err == nil {
		if exclusive || !previous.Mode().IsRegular() {
			dir.close()
			return nil, ErrExists
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		dir.close()
		return nil, err
	}
	stage := stagingPrefix + uuid.NewString()
	file, err := dir.root.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		dir.close()
		return nil, err
	}
	u := &PendingUpload{dir, file, stage, leaf, previous}
	if s.runtimeID != 0 {
		if err := file.Chown(s.runtimeID, s.runtimeID); err != nil {
			u.Finish(false)
			return nil, err
		}
	}
	return u, nil
}

func (u *PendingUpload) WriteAt(b []byte, offset int64) (int, error) {
	return u.file.WriteAt(b, offset)
}

// A long upload can outlive a directory rename or an ownership change.
func (u *PendingUpload) CheckParent(s *Scope, parent string) error {
	current, err := s.Stat(parent)
	if err != nil {
		return err
	}
	original, err := u.dir.handle.Stat()
	if err != nil || !os.SameFile(original, current) {
		return ErrConflict
	}
	return nil
}

func (u *PendingUpload) Finish(commit bool) error {
	defer u.dir.close()
	published := false
	defer func() {
		if !published {
			_ = u.dir.root.Remove(u.stage)
		}
	}()
	if !commit {
		return u.file.Close()
	}
	info, err := u.file.Stat()
	if err == nil {
		err = u.file.Sync()
	}
	if err = errors.Join(err, u.file.Close()); err != nil {
		return err
	}
	mutation.Lock()
	defer mutation.Unlock()
	staged, err := u.dir.root.Lstat(u.stage)
	if err != nil || !os.SameFile(staged, info) {
		return ErrConflict
	}
	if u.original == nil {
		err = noReplace(u.dir, u.stage, u.dir, u.leaf)
	} else {
		current, e := u.dir.root.Lstat(u.leaf)
		if e != nil || !os.SameFile(current, u.original) || !current.ModTime().Equal(u.original.ModTime()) {
			return ErrConflict
		}
		err = u.dir.root.Rename(u.stage, u.leaf)
	}
	published = err == nil
	return err
}
