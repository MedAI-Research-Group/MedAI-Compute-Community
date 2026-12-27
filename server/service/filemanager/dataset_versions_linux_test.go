package filemanager

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

func versionFixture(t *testing.T) (*Scope, string) {
	t.Helper()
	base := t.TempDir()
	t.Setenv("EVAL_DATASETS_ROOT", base)
	s, err := OpenDatasets(instance.DatasetPrivate, 7, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	dir := filepath.Join(base, ".medai-dataset-collections/private/7/.medai-versions/2")
	if err := os.MkdirAll(filepath.Join(dir, "a"), 0700); err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func TestDatasetVersionManifest(t *testing.T) {
	s, dir := versionFixture(t)
	if _, err := s.VerifyDatasetVersion(t.Context(), 2); err == nil {
		t.Fatal("empty manifest accepted")
	}
	for _, p := range []string{"z", "a/x"} {
		if err := os.WriteFile(filepath.Join(dir, p), []byte("abc"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const digest = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	got, err := s.VerifyDatasetVersion(t.Context(), 2)
	if err != nil || !slices.Equal(got, []instance.DatasetFile{{Path: "a/x", Size: 3, SHA256: digest}, {Path: "z", Size: 3, SHA256: digest}}) {
		t.Fatalf("%+v %v", got, err)
	}
	v, err := s.OpenDatasetVersion(2)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	page, err := v.List("", true, false)
	if err != nil || page.Writable || len(page.Entries) != 2 || page.Path != "" {
		t.Fatalf("%+v %v", page, err)
	}
}

func TestDatasetVersionCopyAndRemove(t *testing.T) {
	s, dir := versionFixture(t)
	p := filepath.Join(dir, "a/x")
	if err := os.WriteFile(p, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	manifest, err := s.VerifyDatasetVersion(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := OpenDatasets(instance.DatasetPublic, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	bad := slices.Clone(manifest)
	bad[0].SHA256 = "invalid"
	if err := dst.CopyDatasetVersion(ctx, s, 2, 3, bad); err == nil {
		t.Fatal("accepted wrong digest")
	}
	if _, err := dst.OpenDatasetVersion(3); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial copy visible: %v", err)
	}
	// A process exit before the final rename must not strand a second
	// allocation when the administrator cancels the publication.
	partial := filepath.Join(dst.datasetPath, versionStore, stagingPrefix+"publish-3")
	if err := os.Mkdir(partial, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(partial, "incomplete"), []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := dst.RemoveDatasetVersion(3); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(partial); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("abandoned publication still consumes space: %v", err)
	}
	for range 2 {
		if err := dst.CopyDatasetVersion(ctx, s, 2, 3, manifest); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(p, []byte("def"), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := s.VerifyDatasetVersion(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := dst.CopyDatasetVersion(ctx, s, 2, 3, changed); err == nil {
		t.Fatal("overwrote published version")
	}
	got, err := dst.VerifyDatasetVersion(ctx, 3)
	if err != nil || !slices.Equal(got, manifest) {
		t.Fatalf("copy changed: %+v %v", got, err)
	}
	for range 2 {
		if err := dst.RemoveDatasetVersion(3); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dst.OpenDatasetVersion(3); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("version still visible: %v", err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal(err)
	}
}
