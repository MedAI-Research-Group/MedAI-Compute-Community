package filemanager

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"syscall"

	"golang.org/x/sys/unix"
)

type Usage struct {
	Bytes     uint64 `json:"bytes"`
	DiskBytes uint64 `json:"diskBytes"`
}

func (s *Scope) Usage(ctx context.Context) (Usage, error) {
	var total Usage
	seen := make(map[[2]uint64]bool)
	count := func(info fs.FileInfo) {
		stat := info.Sys().(*syscall.Stat_t)
		if !info.IsDir() && stat.Nlink > 1 {
			key := [2]uint64{stat.Dev, stat.Ino}
			if seen[key] {
				return
			}
			seen[key] = true
		}
		if info.Mode().IsRegular() {
			total.Bytes += uint64(info.Size())
		}
		total.DiskBytes += uint64(max(stat.Blocks, 0)) * 512
	}
	root, err := s.root.Stat(".")
	if err != nil {
		return total, err
	}
	count(root)
	err = s.walkUsage(ctx, ".", count)
	return total, err
}

func (s *Scope) walkUsage(ctx context.Context, name string, count func(fs.FileInfo)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := s.root.OpenFile(name, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, readErr := dir.ReadDir(128)
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			count(info)
			if info.IsDir() {
				if err := s.walkUsage(ctx, path.Join(name, entry.Name()), count); err != nil {
					return err
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}
