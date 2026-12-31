package filemanager

import (
	"context"
	"errors"
	"io/fs"
	"path"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

// LibraryTree is derived from a catalog row, never from a client-supplied path.
// Both version IDs and model receipt names are unique across all collections.
type LibraryTree struct {
	ID       uint
	ModelDir string
}

func (t LibraryTree) parts() (dir, name, stage string, err error) {
	if t.ID == 0 {
		return "", "", "", ErrRestricted
	}
	dir, name = versionStore, versionName(t.ID)
	if t.ModelDir != "" {
		if !ValidModelDirectory(t.ModelDir) {
			return "", "", "", ErrRestricted
		}
		dir, name = ".models", t.ModelDir
	}
	return dir, name, stagingPrefix + "private-" + versionName(t.ID), nil
}

func (s *Scope) CheckPrivateSlot(t LibraryTree) error {
	dir, name, stage, err := t.parts()
	if err != nil || !s.privateVersion(path.Join(dir, name)) {
		return ErrRestricted
	}
	store, err := s.libraryStore(dir, true)
	if err != nil {
		return err
	}
	defer store.Close()
	for _, leaf := range []string{name, stage, liveName(t.ID)} {
		if _, err := store.root.Lstat(leaf); !errors.Is(err, fs.ErrNotExist) {
			return ErrExists
		}
	}
	return nil
}

func (s *Scope) CopyPublicTree(ctx context.Context, public *Scope, t LibraryTree, manifest []instance.DatasetFile) error {
	dir, name, stage, err := t.parts()
	if err != nil || len(manifest) == 0 || public == nil || !s.privateVersion(path.Join(dir, name)) {
		return ErrRestricted
	}
	src, err := public.PublicAppendRoot(instance.DatasetVersion{ID: t.ID, Visibility: instance.DatasetPublic}, t.ModelDir)
	if err != nil {
		return err
	}
	defer src.Close()
	store, err := s.libraryStore(dir, true)
	if err != nil {
		return err
	}
	defer store.Close()
	return store.copyVerifiedTree(ctx, src, name, stage, manifest)
}

// The caller has a durable cleanup decision. Never follow a path outside the pinned store.
func (s *Scope) RemoveMoveTree(t LibraryTree) error {
	dir, name, stage, err := t.parts()
	if err != nil {
		return err
	}
	if s.datasetPath != path.Join(DatasetRoot(), datasetCollections, "public") && !s.privateVersion(path.Join(dir, name)) {
		return ErrRestricted
	}
	store, err := s.libraryStore(dir, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer store.Close()
	if err = store.removeVersionTree(stage); err != nil {
		return err
	}
	return store.removeVersionTree(name)
}
