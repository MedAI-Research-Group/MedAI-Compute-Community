//go:build linux

package modellibrary

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"

	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
)

type File struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func validRelativePath(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.ContainsAny(name, "\\:") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func isWeight(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".pt", ".pth", ".safetensors", ".ckpt", ".bin":
		return true
	}
	return false
}

func ValidateManifest(files []File) (int64, error) {
	seen := make(map[string]bool, len(files))
	var total int64
	hasWeight := false
	for _, f := range files {
		if !validRelativePath(f.Path) || seen[f.Path] {
			return 0, fmt.Errorf("模型文件路径无效或重复 %q", f.Path)
		}
		seen[f.Path] = true
		if f.Size < 0 || f.Size > math.MaxInt64-total {
			return 0, fmt.Errorf("模型文件大小无效或总大小溢出 %q", f.Path)
		}
		total += f.Size
		if isWeight(f.Path) {
			if f.Size == 0 {
				return 0, fmt.Errorf("权重文件为空 %q", f.Path)
			}
			hasWeight = true
		}
		if s := f.SHA256; s != "" {
			if len(s) != 64 || strings.Trim(s, "0123456789abcdef") != "" {
				return 0, fmt.Errorf("SHA256 格式无效 %q", f.Path)
			}
		}
	}
	if !hasWeight {
		return 0, fmt.Errorf("模型缺少权重文件")
	}
	for name := range seen {
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if seen[dir] {
				return 0, fmt.Errorf("模型文件与目录冲突 %q", dir)
			}
		}
	}
	return total, nil
}

func weightIndex(name string) (string, bool) {
	weight, ok := strings.CutSuffix(name, ".index.json")
	return weight, ok && isWeight(weight)
}

// VerifyIndices runs after transfer has verified every staged byte. Inspect
// only shard maps here so incomplete folders can still be discarded before
// the atomic handoff. Registration verifies the final tree independently.
func VerifyIndices(ctx context.Context, root *os.Root, files []File) error {
	return VerifyAddedIndices(ctx, root, nil, files)
}

// New shard maps may refer to existing weights. Only newly uploaded maps
// are read from staging, after their transfer hashes have been verified.
func VerifyAddedIndices(ctx context.Context, root *os.Root, base, files []File) error {
	positions := filePositions(base)
	for i, f := range files {
		positions[f.Path] = len(base) + i
	}
	for _, f := range files {
		if _, ok := weightIndex(f.Path); !ok {
			continue
		}
		info, err := root.Lstat(f.Path)
		if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size || hasMultipleLinks(info) {
			return ErrContent
		}
		if err := verifyFile(ctx, root, &f, info, nil, positions); err != nil {
			return err
		}
	}
	return nil
}

func filePositions(files []File) map[string]int {
	positions := make(map[string]int, len(files))
	for i, f := range files {
		positions[f.Path] = i
	}
	return positions
}

// VerifyDirectory returns a copy in declaration order with verified digests.
func VerifyDirectory(ctx context.Context, dir string, declared []File) ([]File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := ValidateManifest(declared); err != nil {
		return nil, err
	}
	base, err := os.Lstat(filepath.Clean(dir))
	if err != nil || !base.IsDir() {
		return nil, fmt.Errorf("模型根目录无效")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(base, opened) {
		return nil, fmt.Errorf("模型根目录已变化")
	}
	verified := append([]File(nil), declared...)
	positions := filePositions(declared)
	snapshots := make(map[string]fs.FileInfo)
	links := filemanager.CheckLibraryLinks(dir)
	defer links.Close()
	buf := make([]byte, 256*1024)
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := root.Lstat(name)
		if err != nil {
			return err
		}
		snapshots[name] = info
		if info.IsDir() {
			return nil
		}
		i, ok := positions[name]
		if !ok || !info.Mode().IsRegular() || info.Size() != declared[i].Size || !links.Valid(name, info) {
			return fmt.Errorf("模型文件类型或大小与清单不符 %q", name)
		}
		return verifyFile(ctx, root, &verified[i], info, buf, positions)
	})
	if err != nil {
		return nil, err
	}
	for _, f := range declared {
		if info := snapshots[f.Path]; info == nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("模型文件缺失 %q", f.Path)
		}
	}
	for name, before := range snapshots {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		now, err := root.Lstat(name)
		if err != nil || !os.SameFile(before, now) || before.Size() != now.Size() || !before.ModTime().Equal(now.ModTime()) {
			return nil, fmt.Errorf("校验期间模型文件已变化 %q", name)
		}
	}
	return verified, nil
}

func hasMultipleLinks(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return !ok || stat.Nlink != 1
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

func verifyFile(ctx context.Context, root *os.Root, f *File, before fs.FileInfo, buf []byte, positions map[string]int) error {
	file, err := root.Open(f.Path)
	if err != nil {
		return err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return fmt.Errorf("模型文件已被替换 %q", f.Path)
	}
	h := sha256.New()
	var dst io.Writer = h
	var index bytes.Buffer
	weightName, isIndex := weightIndex(f.Path)
	if isIndex {
		// Only metadata is buffered, from the same stream that we hash.
		if f.Size > 32<<20 {
			return fmt.Errorf("权重索引超过 32 MiB %q", f.Path)
		}
		dst = io.MultiWriter(h, &index)
	}
	n, err := io.CopyBuffer(dst, contextReader{ctx, io.LimitReader(file, f.Size)}, buf)
	if err != nil {
		return err
	}
	sum := fmt.Sprintf("%x", h.Sum(nil))
	if n != f.Size || f.SHA256 != "" && f.SHA256 != sum {
		return fmt.Errorf("模型文件大小或 SHA256 不符 %q", f.Path)
	}
	f.SHA256 = sum
	if isIndex {
		return verifyShardIndex(weightName, index.Bytes(), positions)
	}
	return nil
}

func verifyShardIndex(weightName string, data []byte, positions map[string]int) error {
	var index struct {
		Weights map[string]string `json:"weight_map"`
	}
	if err := json.Unmarshal(data, &index); err != nil || len(index.Weights) == 0 {
		return fmt.Errorf("权重索引格式无效 %q", weightName)
	}
	for tensor, shard := range index.Weights {
		if tensor == "" || !validRelativePath(shard) || !strings.EqualFold(path.Ext(shard), path.Ext(weightName)) {
			return fmt.Errorf("权重分片路径或类型无效 %q", shard)
		}
		if _, ok := positions[path.Join(path.Dir(weightName), shard)]; !ok {
			return fmt.Errorf("清单缺少权重分片 %q", shard)
		}
	}
	return nil
}
