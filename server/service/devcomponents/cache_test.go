package devcomponents

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testID = "0123456789abcdef0123456789abcdef01234567"

func TestVersionCache(t *testing.T) {
	c := &Cache{root: t.TempDir(), entries: make(map[string]*item)}
	downloads := 0
	gate := make(chan struct{})
	c.fetch = func(_ context.Context, dir, id string) (manifest, int64, error) {
		downloads++
		<-gate
		m := manifest{Commit: id, Version: "1.2.3"}
		for i, name := range archives {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
				return m, 0, err
			}
			m.SHA256[i] = fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
		}
		return m, 12, nil
	}
	if c.Warm("../other") == nil || c.Warm(testID) != nil || c.Warm(testID) != nil {
		t.Fatal("validation or shared job failed")
	}
	if c.Delete(testID) == nil {
		t.Fatal("removed downloading release")
	}
	close(gate)
	for _, uid := range []uint{1, 1, 2} {
		err := c.WithBundle(t.Context(), testID, uid, func(paths [2]string) error {
			if c.Delete(testID) == nil || !strings.HasSuffix(paths[1], archives[1]) {
				t.Fatal("lost active install")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if downloads != 1 || c.Status().Versions[0].Users != 2 {
		t.Fatal("duplicate download or actor")
	}
	if err := os.WriteFile(filepath.Join(c.root, testID, archives[1]), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if c.WithBundle(t.Context(), testID, 3, func([2]string) error { t.Fatal("tampered cache used"); return nil }) == nil {
		t.Fatal("corrupt archive accepted")
	}
	if c.Delete(testID) != nil || len(c.Status().Versions) != 0 {
		t.Fatal("cache cleanup failed")
	}
}
func TestPrune(t *testing.T) {
	c := &Cache{root: t.TempDir(), entries: make(map[string]*item)}
	now := time.Now()
	for i := 0; i < Limit+2; i++ {
		id := fmt.Sprintf("%040x", i)
		c.entries[id] = &item{Entry: Entry{Commit: id, LastUsed: now.Add(-time.Duration(i) * time.Hour)}}
	}
	oldest := c.entries[fmt.Sprintf("%040x", Limit+1)]
	oldest.Active = 1
	c.prune(now, Limit)
	if len(c.entries) != Limit || c.entries[oldest.Commit] != oldest {
		t.Fatal("active or count guard")
	}
	oldest.Active = 0
	c.prune(now.Add(Lifetime), Limit)
	if len(c.entries) != 0 {
		t.Fatal("expiry failed")
	}
}
func TestRejectWrongRelease(t *testing.T) {
	buf := new(bytes.Buffer)
	gz := gzip.NewWriter(buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string]string{"bin/code-server": "binary", "package.json": `{"version":"1.2.3"}`, "product.json": fmt.Sprintf(`{"commit":%q,"quality":"stable"}`, testID)} {
		if err := tw.WriteHeader(&tar.Header{Name: "vscode-server-linux-x64/" + name, Size: int64(len(body)), Mode: 0755}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if tw.Close() != nil || gz.Close() != nil {
		t.Fatal("fixture")
	}
	path := filepath.Join(t.TempDir(), "server")
	response := &http.Response{StatusCode: 200, ContentLength: -1, Body: io.NopCloser(bytes.NewReader(buf.Bytes()))}
	if _, _, err := storeArchive(path+".oversize", response, 1); err == nil {
		t.Fatal("oversize")
	}
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if v, err := inspect(path, testID, false); err != nil || v != "1.2.3" {
		t.Fatal(err)
	}
	if _, err := inspect(path, strings.Repeat("a", 40), false); err == nil {
		t.Fatal("wrong commit")
	}
}
