//go:build linux

package modellibrary

import (
	"context"
	"errors"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateManifest(t *testing.T) {
	for _, ext := range []string{".pth", ".pt", ".ckpt", ".safetensors"} {
		files := []File{{Path: "模型/model" + ext, Size: 7, SHA256: strings.Repeat("af", 32)}, {Path: "config.json", Size: 2}, {Path: "tokenizer/empty"}}
		if total, err := ValidateManifest(files); total != 9 || err != nil {
			t.Fatalf("%s: %d %v", ext, total, err)
		}
	}
	weight := File{Path: "model.pt", Size: 1}
	for _, files := range [][]File{nil, {{Path: "config.json", Size: 1}}, {weight, weight}, {weight, {Path: "model.pt/a"}}, {{Path: "model.pt/a"}, weight}, {weight, {Path: "empty.pth"}}, {weight, {Path: "bad", Size: -1}}, {weight, {Path: "large", Size: math.MaxInt64}}} {
		if _, err := ValidateManifest(files); err == nil {
			t.Errorf("accepted %+v", files)
		}
	}
	for _, name := range []string{"", ".", "/a", "a//b", "a/../b", "../a", "a/", "a/./b", "C:/a", "a\\b", "a\x00b", "a\nb"} {
		if _, err := ValidateManifest([]File{weight, {Path: name}}); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	for _, sum := range []string{"abc", strings.Repeat("A", 64), strings.Repeat("z", 64)} {
		if _, err := ValidateManifest([]File{weight, {Path: "config", SHA256: sum}}); err == nil {
			t.Errorf("accepted %q", sum)
		}
	}
}

func writeModelFile(t *testing.T, dir, name, data string) File {
	t.Helper()
	dst := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return File{Path: name, Size: int64(len(data))}
}

func TestVerifyDirectory(t *testing.T) {
	dir := t.TempDir()
	files := []File{writeModelFile(t, dir, "weights/model.pt", "abc"), writeModelFile(t, dir, "config.json", "{}")}
	got, err := VerifyDirectory(t.Context(), dir, files)
	if err != nil || len(got) != 2 || got[0].Path != files[0].Path || got[0].SHA256 != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" || got[1].SHA256 == "" || files[0].SHA256 != "" {
		t.Fatalf("got %+v %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := VerifyDirectory(ctx, dir, files); !errors.Is(err, context.Canceled) {
		t.Errorf("cancel: %v", err)
	}
	if _, err := VerifyDirectory(t.Context(), dir, files[:1]); err == nil {
		t.Error("extra file accepted")
	}
	writeModelFile(t, dir, files[0].Path, "xyz")
	if _, err := VerifyDirectory(t.Context(), dir, got); err == nil {
		t.Error("changed content accepted")
	}
	writeModelFile(t, dir, files[0].Path, "x")
	if _, err := VerifyDirectory(t.Context(), dir, files); err == nil {
		t.Error("changed size accepted")
	}
	if err := os.Remove(filepath.Join(dir, files[0].Path)); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyDirectory(t.Context(), dir, files); err == nil {
		t.Error("missing weight accepted")
	}
}

func TestStagedShardIndices(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := []File{
		writeModelFile(t, dir, "net/model.safetensors.index.json", `{"weight_map":{"a":"shard.safetensors"}}`),
		writeModelFile(t, dir, "other/shard.safetensors", "abc"),
	}
	if err := VerifyIndices(t.Context(), root, files); err == nil {
		t.Fatal("accepted missing shard before publishing a transfer")
	}
	files = append(files, writeModelFile(t, dir, "net/shard.safetensors", "xyz"))
	if err := VerifyIndices(t.Context(), root, files); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyDirectoryRejectsLinks(t *testing.T) {
	for kind, link := range map[string]func(string, string) error{"symlink": os.Symlink, "hardlink": os.Link} {
		t.Run(kind, func(t *testing.T) {
			dir, outside := t.TempDir(), t.TempDir()
			weight := writeModelFile(t, outside, "model.pt", "abc")
			if err := link(filepath.Join(outside, weight.Path), filepath.Join(dir, weight.Path)); err != nil {
				t.Skipf("cannot create link: %v", err)
			}
			if _, err := VerifyDirectory(t.Context(), dir, []File{weight}); err == nil {
				t.Fatal("external link accepted")
			}
		})
	}
}

func TestVerifyDirectoryRejectsSocket(t *testing.T) {
	dir := t.TempDir()
	weight := writeModelFile(t, dir, "model.pt", "abc")
	socket, err := net.Listen("unix", filepath.Join(dir, "socket"))
	if err != nil {
		t.Skipf("unix socket unavailable: %v", err)
	}
	defer socket.Close()
	if _, err := VerifyDirectory(t.Context(), dir, []File{weight, {Path: "socket"}}); err == nil {
		t.Fatal("socket accepted")
	}
}
func TestVerifyDirectoryShardIndex(t *testing.T) {
	dir := t.TempDir()
	shard := writeModelFile(t, dir, "model/sub/one.safetensors", "abc")
	config := writeModelFile(t, dir, "model/config.json", "{}")
	for _, tc := range []struct {
		data  string
		valid bool
	}{
		{`{"weight_map":{"a":"sub/one.safetensors","b":"sub/one.safetensors"}}`, true},
		{`{"weight_map":{"a":"sub/one.safetensors","b":"missing.safetensors"}}`, false},
		{`{"weight_map":{"a":"config.json"}}`, false},
		{`{"weight_map":{"a":"../model/sub/one.safetensors"}}`, false},
		{`{"weight_map":{}}`, false},
		{`{}{}`, false},
		{`not json`, false},
	} {
		idx := writeModelFile(t, dir, "model/model.safetensors.index.json", tc.data)
		if _, err := VerifyDirectory(t.Context(), dir, []File{idx, shard, config}); (err == nil) != tc.valid {
			t.Errorf("index %s: %v", tc.data, err)
		}
	}
}
