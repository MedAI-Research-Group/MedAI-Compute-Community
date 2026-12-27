package checkpoint

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

type Store interface {
	Open(string) (io.ReadCloser, int64, error)
	// Publish must enforce quota, sync and publish atomically without replacing.
	Publish(string, func(io.Writer) error) error
}
type Index struct {
	Selection
	Run    string `json:"run"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

var (
	ErrDuplicate = errors.New("重复或未改善的指标，已复核并保留原最佳副本")
	ErrStorage   = errors.New("无法写入最佳副本，请检查硬配额、磁盘空间和写权限")
	checksum     = regexp.MustCompile("^[0-9a-f]{64}$")
)

func Verify(ctx context.Context, s Store, b Index) error {
	f, size, err := s.Open(b.Path)
	if err != nil {
		return errors.New("最佳副本已清理或不可读")
	}
	defer f.Close()
	if size != b.Size {
		return invalid
	}
	return Copy(ctx, io.Discard, f, size, b.SHA256, b.Run, b.Step)
}

func Save(ctx context.Context, s Store, run string, c Selection, old *Index) (*Index, error) {
	if old != nil && old.Run == run && old.Rule == c.Rule {
		worse := c.Direction == "max" && c.Value < old.Value || c.Direction == "min" && c.Value > old.Value
		if worse || c.Value == old.Value && c.Time >= old.Time {
			err := Verify(ctx, s, *old)
			if err == nil {
				return old, ErrDuplicate
			}
			if worse || c.Step != old.Step {
				return old, err
			}
		}
	}
	name := fmt.Sprintf("medai-%s.events/%s-%d.safetensors", run, c.Source, c.Step)
	f, size, err := s.Open(name)
	if err != nil {
		return old, fmt.Errorf("第 %d 步检查点缺失或不可读", c.Step)
	}
	defer f.Close()
	marker, _, err := s.Open(name + ".sha256")
	if err != nil {
		return old, errors.New("缺少 SHA-256 完成标记，请等待写入结束")
	}
	defer marker.Close()
	b, err := io.ReadAll(io.LimitReader(marker, 67))
	hash := strings.TrimSpace(string(b))
	if err != nil || len(b) > 66 || !checksum.MatchString(hash) {
		return old, errors.New("SHA-256 完成标记无效")
	}
	next := &Index{Selection: c, Run: run, Path: "medai-best-" + run + "-" + uuid.NewString() + ".safetensors", Size: size, SHA256: hash}
	if err := s.Publish(next.Path, func(w io.Writer) error {
		return Copy(ctx, w, f, size, hash, run, c.Step)
	}); err != nil {
		return old, err
	}
	if err := Verify(ctx, s, *next); err != nil {
		return old, err
	}
	return next, nil
}
