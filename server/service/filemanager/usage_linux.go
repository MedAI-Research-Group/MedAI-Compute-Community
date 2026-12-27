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
	return s.UsageWithReadOnlyRoots(ctx, nil)
}

// On unmetered filesystems an operator can register the footprint of a
// read-only top-level directory instead of walking millions of files on every request.
func (s *Scope) UsageWithReadOnlyRoots(ctx context.Context, roots map[string]Usage) (Usage, error) {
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
	err = s.walkUsage(ctx, ".", count, roots, &total)
	return total, err
}

func (s *Scope) walkUsage(ctx context.Context, name string, count func(fs.FileInfo), roots map[string]Usage, total *Usage) error {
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
			if usage, ok := roots[entry.Name()]; ok && info.IsDir() {
				total.Bytes += usage.Bytes
				total.DiskBytes += usage.DiskBytes
				continue
			}
			count(info)
			if info.IsDir() {
				if err := s.walkUsage(ctx, path.Join(name, entry.Name()), count, nil, total); err != nil {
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
