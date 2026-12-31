package filemanager

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"regexp"
	"strings"
	"syscall"
)

// Probe only conventional Python installation directories. Never read package
// contents or walk a user's training data to discover environments.
type PythonInventory struct {
	Bytes         int64
	Partial       bool
	Distributions []string
}

var pythonLib = regexp.MustCompile(`^python[23]\.[0-9]{1,2}t?$`)

func (s *Scope) PythonInventory(ctx context.Context) PythonInventory {
	var result PythonInventory
	remaining := 150000
	seen := map[[2]uint64]bool{}
	if s.host || s.datasetPath != "" {
		return PythonInventory{Partial: true}
	}
	root, err := s.root.Stat(".")
	if err != nil {
		return PythonInventory{Partial: true}
	}
	device := root.Sys().(*syscall.Stat_t).Dev

	// Pin each directory without resolving links, even when a directory is
	// replaced while we measure it. Only return relative installation metadata.
	list := func(name string, limit int) []os.FileInfo {
		if ctx.Err() != nil || remaining <= 0 || s.allowed(name) != nil {
			result.Partial = true
			return nil
		}
		pinned, err := s.openPinned(name)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) && !errors.Is(err, ErrSymlink) {
				result.Partial = true
			}
			return nil
		}
		defer pinned.Close()
		info, err := pinned.Stat()
		if err != nil || !info.IsDir() || info.Sys().(*syscall.Stat_t).Dev != device {
			return nil
		}
		dir, err := os.Open(fdPath(pinned))
		if err != nil {
			result.Partial = true
			return nil
		}
		defer dir.Close()
		limit = min(limit, remaining)
		// Return names and stats while the pinned directory descriptor is live.
		rows, err := dir.Readdir(limit + 1)
		if err != nil && !errors.Is(err, io.EOF) || len(rows) > limit {
			result.Partial = true
			rows = rows[:min(len(rows), limit)]
		}
		remaining -= len(rows)
		return rows
	}
	var measure func(string, int)
	measure = func(dir string, depth int) {
		if depth > 40 {
			result.Partial = true
			return
		}
		for _, entry := range list(dir, remaining) {
			if ctx.Err() != nil {
				result.Partial = true
				return
			}
			if entry.Mode()&os.ModeSymlink != 0 {
				continue
			}
			name := path.Join(dir, entry.Name())
			if entry.IsDir() {
				if depth == 0 && strings.HasSuffix(entry.Name(), ".dist-info") {
					result.Distributions = append(result.Distributions, name)
				}
				measure(name, depth+1)
			} else if entry.Mode().IsRegular() {
				st := entry.Sys().(*syscall.Stat_t)
				if st.Dev != device {
					result.Partial = true
					continue
				}
				if st.Nlink > 1 {
					key := [2]uint64{st.Dev, st.Ino}
					if seen[key] {
						continue
					}
					seen[key] = true
				}
				result.Bytes += entry.Size()
			}
		}
	}
	roots := []string{".local", ".venv", "venv", "env", "miniconda3", "anaconda3", "miniforge3", ".conda"}
	for _, parent := range []string{".conda/envs", "miniconda3/envs", "anaconda3/envs", "miniforge3/envs", "envs"} {
		for _, entry := range list(parent, 64) {
			if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
				roots = append(roots, path.Join(parent, entry.Name()))
			}
		}
	}
	for _, prefix := range roots {
		lib := path.Join(prefix, "lib")
		for _, entry := range list(lib, 2048) {
			if entry.IsDir() && pythonLib.MatchString(entry.Name()) {
				measure(path.Join(lib, entry.Name(), "site-packages"), 0)
			}
		}
	}
	return result
}
