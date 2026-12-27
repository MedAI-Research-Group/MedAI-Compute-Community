package transfer

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func sourceDB(t *testing.T) context.Context {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "sources.db")))
	if err != nil {
		t.Fatal(err)
	}
	old := global.GVA_DB
	global.GVA_DB = db
	t.Cleanup(func() { global.GVA_DB = old; sql, _ := db.DB(); sql.Close() })
	if err = db.AutoMigrate(&Grant{}, &system.SysUser{}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint{1, 2} {
		user := system.SysUser{Enable: 1}
		user.ID = id
		if err = db.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
	}
	return t.Context()
}

func sourceFiles(t *testing.T, p sourceProfile) {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "profiles.json")
	raw, err := json.Marshal(map[string]sourceProfile{"lab": p})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(cfg, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDAI_TRANSFER_PROFILES", cfg)
}

const abcHash = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"

func TestServerSourceGrant(t *testing.T) {
	ctx := sourceDB(t)
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "allowed"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "allowed", "a"), []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	p := sourceProfile{Source: "server", Root: root}
	sourceFiles(t, p)
	g, err := GrantSource(ctx, Request{OwnerID: 1, Source: "server", Label: "lab", Profile: "lab", Path: "allowed"})
	if err != nil || g.ID == 0 {
		t.Fatal(err)
	}
	req := Request{Source: "server", SourceID: g.ID}
	if entries, err := Browse(ctx, 1, req); err != nil || len(entries) != 1 || entries[0].Name != "a" {
		t.Fatalf("browse %v %v", entries, err)
	}
	if _, err := Browse(ctx, 2, req); err == nil {
		t.Fatal("cross-account browse")
	}
	for _, bad := range []string{"/etc", "..", "a/../a", "a\\b"} {
		badReq := req
		badReq.SourcePath = bad
		if _, _, err := Inspect(ctx, 1, badReq); err == nil {
			t.Fatal("unsafe path", bad)
		}
	}
	files, dir, err := Inspect(ctx, 1, req)
	if err != nil || !dir || len(files) != 1 || files[0].Path != "a" || files[0].SHA256 != abcHash {
		t.Fatalf("inspect %v %v", files, err)
	}
	j := &Job{Request: req, OwnerID: 1}
	files[0].Received = 1
	reader, err := OpenSource(ctx, j, files[0])
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || string(b) != "bc" {
		t.Fatalf("read %q %v", b, err)
	}
	if err = os.Symlink(root, filepath.Join(root, "allowed", "link")); err != nil {
		t.Fatal(err)
	}
	if _, _, err = Inspect(ctx, 1, req); err == nil {
		t.Fatal("directory with link accepted")
	}
	if err = RevokeSource(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = OpenSource(ctx, j, files[0]); err == nil {
		t.Fatal("resumed after revocation")
	}
	if err = CheckSource(ctx, j); err == nil {
		t.Fatal("revoked before delivery")
	}
}

func TestRemoteApprovalReadsOnlyMetadata(t *testing.T) {
	ctx := sourceDB(t)
	p, reads := fakeSource(t)
	p.Manifest = filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(p.Manifest, []byte(`{"study/a":"`+abcHash+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	sourceFiles(t, p)
	seed, err := connectSource(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	defer seed.Close()
	if err = seed.client.MkdirAll("/published/study"); err != nil {
		t.Fatal(err)
	}
	file, err := seed.client.Create("/published/study/a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	file.Close()
	grant, err := GrantSource(ctx, Request{OwnerID: 1, Source: "remote", Label: "data", Profile: "lab", Path: "study"})
	if err != nil {
		t.Fatal(err)
	}
	req := Request{Source: "remote", SourceID: grant.ID, SourcePath: "a"}
	files, dir, err := Inspect(ctx, 1, req)
	if err != nil || dir || len(files) != 1 || files[0].SHA256 != abcHash || reads.reads.Load() != 0 {
		t.Fatalf("inspection %v %v", files, err)
	}
	req.Files = files
	job := &Job{Request: req, OwnerID: 1}
	if err = CheckSource(ctx, job); err != nil {
		t.Fatal(err)
	}
	files[0].Received = 1
	stream, err := OpenSource(ctx, job, files[0])
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(stream)
	stream.Close()
	if err != nil || string(got) != "bc" {
		t.Fatal(err, string(got))
	}
	if err = os.WriteFile(p.Manifest, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = CheckSource(ctx, job); err == nil {
		t.Fatal("missing manifest entry accepted")
	}
	if _, err = OpenSource(ctx, job, files[0]); err == nil {
		t.Fatal("missing manifest entry accepted on resume")
	}
	p.Address = "127.0.0.1:1"
	sourceFiles(t, p)
	if _, err = Browse(ctx, 1, Request{Source: "remote", SourceID: grant.ID}); err != errProfile {
		t.Fatal("profile change was not rejected", err)
	}
}
