package filemanager

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"testing"

	"github.com/google/uuid"
)

func TestTransferArchives(t *testing.T) {
	for _, format := range []string{"zip", "tar.gz"} {
		for _, tc := range []struct {
			entry       string
			limit       int64
			link, valid bool
		}{
			{"train/x", 3, false, true}, {"../escape", 3, false, false}, {"x", 2, false, false}, {"link", 3, true, false},
		} {
			t.Run(fmt.Sprint(format, tc), func(t *testing.T) {
				var buf bytes.Buffer
				if format == "zip" {
					w := zip.NewWriter(&buf)
					h := &zip.FileHeader{Name: tc.entry}
					if tc.link {
						h.SetMode(fs.ModeSymlink | 0777)
					}
					f, err := w.CreateHeader(h)
					if err != nil {
						t.Fatal(err)
					}
					if _, err = f.Write([]byte("abc")); err != nil {
						t.Fatal(err)
					}
					if err = w.Close(); err != nil {
						t.Fatal(err)
					}
				} else {
					gz := gzip.NewWriter(&buf)
					w := tar.NewWriter(gz)
					h := &tar.Header{Name: tc.entry, Size: 3, Typeflag: tar.TypeReg}
					if tc.link {
						h.Typeflag = tar.TypeSymlink
						h.Linkname = "../other"
						h.Size = 0
					}
					if err := w.WriteHeader(h); err != nil {
						t.Fatal(err)
					}
					if !tc.link {
						if _, err := w.Write([]byte("abc")); err != nil {
							t.Fatal(err)
						}
					}
					if err := errors.Join(w.Close(), gz.Close()); err != nil {
						t.Fatal(err)
					}
				}
				root := t.TempDir()
				s, err := OpenWorkspace(root)
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				spec := TransferSpec{Key: uuid.NewString(), Destination: "datasets/id/v1", Extract: true, ExpandedSize: tc.limit, Files: []TransferFile{{Path: "data." + format, Size: int64(buf.Len()), SHA256: fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))}}}
				if err = s.WriteTransfer(t.Context(), spec, 0, 0, buf.Bytes()); err != nil {
					t.Fatal(err)
				}
				err = s.VerifyTransfer(t.Context(), spec)
				if !tc.valid {
					if !errors.Is(err, ErrTransferContent) || s.PublishTransfer(spec) == nil {
						t.Fatal("unsafe archive", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if err = s.PublishTransfer(spec); err != nil {
					t.Fatal(err)
				}
				copy := []TransferFile{{Path: "train/x", Size: 3, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("abc")))}}
				if err = s.CheckExpandedTransfer(spec.Key, copy); err != nil {
					t.Fatal(err)
				}
				copy[0].SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte("xyz")))
				if s.CheckExpandedTransfer(spec.Key, copy) == nil {
					t.Fatal("changed extracted file accepted")
				}
				if b, err := os.ReadFile(root + "/datasets/id/v1/train/x"); err != nil || string(b) != "abc" {
					t.Fatal(string(b), err)
				}
			})
		}
	}
}
