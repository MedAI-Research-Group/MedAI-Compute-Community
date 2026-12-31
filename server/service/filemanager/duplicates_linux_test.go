package filemanager

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

func TestDuplicateArchive(t *testing.T) {
	ctx := t.Context()
	dir, retained := t.TempDir(), t.TempDir()
	for _, name := range []string{"/tmp", "..", ".", "a/b", "a/../b", datasetCollections + "/private/1", stagingPrefix + "duplicate-1"} {
		if archiveName(name) {
			t.Fatal("unsafe", name)
		}
	}
	old := filepath.Join(dir, "old")
	if err := os.Mkdir(old, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(dir, name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(old, "a", "abc")
	write(retained, "a", "abc")
	write(retained, "b", "additional file")
	root := func(dir string) *Scope {
		s, e := openArchive(dir)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	archive, keep := root(dir), root(retained)
	defer archive.Close()
	defer keep.Close()
	if err := os.Symlink("old", filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	names, skipped, err := archive.historyDirs()
	if err != nil || skipped != 1 || len(names) != 1 || names[0] != "old" || archive.historyIdle("old", nil) {
		t.Fatal(names, skipped, err)
	}
	if err = os.Remove(filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if !archive.historyIdle("old", nil) || archive.historyIdle("old", []instance.Instance{{MountedDatasets: []string{"public:old/data"}}}) {
		t.Fatal("legacy references")
	}
	prove := func() (TreeProof, error) {
		s, e := archive.archiveDir("old")
		if e != nil {
			t.Fatal(e)
		}
		defer s.Close()
		return s.ProveTree(ctx, keep)
	}
	if err = os.Link(filepath.Join(old, "a"), filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	if _, e := prove(); e == nil {
		t.Fatal("hard link")
	}
	if err = os.Remove(filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("a", filepath.Join(old, "link")); err != nil {
		t.Fatal(err)
	}
	if _, e := prove(); e == nil {
		t.Fatal("symlink")
	}
	if err = os.Remove(filepath.Join(old, "link")); err != nil {
		t.Fatal(err)
	}
	proof, e := prove()
	if e != nil || proof.Size != 3 || proof.Files != 1 {
		t.Fatal(proof, e)
	}
	stage, finish, e := root(dir).stageHistory("old", proof)
	if e != nil {
		t.Fatal(e)
	}
	write(retained, "a", "xyz")
	if _, e = stage.ProveTree(ctx, keep); !errors.Is(e, ErrDifferent) {
		t.Fatal(e)
	}
	stage.Close()
	if e = finish(false); e != nil {
		t.Fatal(e)
	}
	write(retained, "a", "abc")
	proof, e = prove()
	if e != nil {
		t.Fatal(e)
	}
	stage, finish, e = root(dir).stageHistory("old", proof)
	if e != nil {
		t.Fatal(e)
	}
	if again, e := stage.ProveTree(ctx, keep); e != nil || again != proof {
		t.Fatal("staging changed proof", again, proof, e)
	}
	stage.Close()
	if e = finish(true); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(old); !os.IsNotExist(e) {
		t.Fatal("archive survived", e)
	}
	if _, e = os.Stat(filepath.Join(retained, "a")); e != nil {
		t.Fatal(e)
	}
}
