package filemanager

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/google/uuid"
)

func TestTransferLibrary(t *testing.T) {
	base := t.TempDir()
	t.Setenv("EVAL_DATASETS_ROOT", base)
	s, err := OpenDatasets(instance.DatasetPrivate, 7, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	spec := TransferSpec{Key: uuid.NewString(), Folder: true, Files: []TransferFile{{Path: "weights/empty", SHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}}}
	for _, dest := range []string{".medai-versions/2", ".models/task-7"} {
		spec.Destination = dest
		spec.Library = false
		if _, err = s.TransferExists(spec); err == nil {
			t.Fatal("accepted reserved destination")
		}
		spec.Library = true
		if exists, err := s.TransferExists(spec); err != nil || exists {
			t.Fatal(exists, err)
		}
	}
	for _, dest := range []string{".medai-versions/../2", ".models/task-1/x", ".models/task-a", ".medai-versions/0"} {
		spec.Destination = dest
		if _, err = s.TransferExists(spec); err == nil {
			t.Fatal("invalid library destination", dest)
		}
	}
	if os.Geteuid() != 0 {
		t.Skip("setting the dedicated reader group requires chown")
	}
	spec.Destination = ".medai-versions/2"
	if err = s.VerifyTransfer(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if err = s.PublishTransfer(spec); err != nil {
		t.Fatal(err)
	}
	for p, mode := range map[string]os.FileMode{"": 0750, "/weights": 0750, "/weights/empty": 0640} {
		info, err := os.Stat(base + "/.medai-dataset-collections/private/7/.medai-versions/2" + p)
		if err != nil || info.Mode().Perm() != mode || info.Sys().(*syscall.Stat_t).Gid != 999999 {
			t.Fatal(info, err)
		}
	}
}

func TestTransferResumeAndRecover(t *testing.T) {
	parent := t.TempDir()
	storage, err := OpenWorkspaceStorage(parent)
	if err != nil {
		t.Fatal(err)
	}
	defer storage.Close()
	if err := storage.Create("work"); err != nil {
		t.Fatal(err)
	}
	open := func() *Scope {
		s, err := storage.Open("work")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	s := open()
	spec := TransferSpec{Key: uuid.NewString(), Destination: "new/data", Files: []TransferFile{{Path: "abc", Size: 3, SHA256: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}}}
	write := func(offset int64, b string) error { return s.WriteTransfer(t.Context(), spec, 0, offset, []byte(b)) }
	if err := write(1, "b"); err == nil {
		t.Fatal("accepted gap")
	}
	if err := write(0, "ab"); err != nil {
		t.Fatal(err)
	}
	if err := write(0, "ab"); err != nil {
		t.Fatal(err)
	}
	if err := write(0, "xx"); !errors.Is(err, ErrTransferContent) {
		t.Fatal(err)
	}
	if n, err := s.TransferUsage(spec); err != nil || n == 0 {
		t.Fatal(n, err)
	}
	if entries, err := os.ReadDir(parent + "/work"); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	if err := s.VerifyTransfer(context.Background(), spec); err == nil {
		t.Fatal("verified incomplete transfer")
	}
	s = open()
	if err := write(2, "c"); err != nil {
		t.Fatal(err)
	}
	if err := s.PublishTransfer(spec); err == nil {
		t.Fatal("published without verification")
	}
	if err := s.VerifyTransfer(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.TransferExists(spec); err != nil || ok {
		t.Fatal(ok, err)
	}
	if err := s.PublishTransfer(spec); err != nil {
		t.Fatal(err)
	}
	s = open()
	if ok, err := s.TransferPublished(spec); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := s.RemoveTransfer(spec); err != nil {
		t.Fatal(err)
	}
	if n, err := s.TransferUsage(spec); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if b, err := os.ReadFile(parent + "/work/new/data"); err != nil || string(b) != "abc" {
		t.Fatal(string(b), err)
	}
}
