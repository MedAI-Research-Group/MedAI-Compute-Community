package filemanager

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"strings"
)

// Bound directory bookkeeping independently of the approved data bytes.
// TAR metadata, padding and extended headers share a separate stream budget.
const (
	maxArchiveEntries = 100000
	maxZipIndex       = 16 << 20
	maxTarOverhead    = 128 << 20
)

type extraction struct {
	ctx       context.Context
	scope     *Scope
	stage     *os.Root
	remaining int64
	entries   map[string]bool
	nodes     map[string]bool
	manifest  []TransferFile
}

// archive/zip constructs the central directory in memory before returning.
// Limit its reads during indexing and reject oversized ZIP64 record counts
// before they can be used to preallocate the file slice.
type zipIndexReader struct {
	*os.File
	budget int
}

func (r *zipIndexReader) ReadAt(p []byte, off int64) (int, error) {
	if r.budget < 0 {
		return r.File.ReadAt(p, off)
	}
	if len(p) > r.budget {
		return 0, ErrTransferContent
	}
	n, err := r.File.ReadAt(p, off)
	r.budget -= n
	if n >= 56 && string(p[:4]) == "PK\x06\x06" && binary.LittleEndian.Uint64(p[32:40]) > maxArchiveEntries {
		return 0, ErrTransferContent
	}
	return n, err
}

func (s *Scope) extractTransfer(ctx context.Context, stage *os.Root, t TransferSpec, files map[string]bool) error {
	if t.ExpandedSize < 0 || t.ExpandedSize > math.MaxInt64-maxTarOverhead {
		return ErrTransferContent
	}
	if err := stage.RemoveAll("payload"); err != nil {
		return err
	}
	if err := stage.Mkdir("payload", 0700); err != nil {
		return err
	}
	f, err := stage.Open("archive")
	if err != nil {
		return err
	}
	defer f.Close()
	x := extraction{ctx: ctx, scope: s, stage: stage, remaining: t.ExpandedSize, entries: files, nodes: map[string]bool{}}
	name := strings.ToLower(t.Files[0].Path)
	switch {
	case strings.HasSuffix(name, ".zip"):
		err = x.zip(f, t.Files[0].Size)
	case strings.HasSuffix(name, ".tar.gz"), strings.HasSuffix(name, ".tgz"):
		err = x.tar(f)
	default:
		return ErrTransferContent
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var disk *os.PathError
		if errors.As(err, &disk) && !errors.Is(err, fs.ErrExist) {
			return err
		}
		return ErrTransferContent
	}
	if len(x.manifest) == 0 {
		return ErrTransferContent
	}
	// Persist only a digest, outside the payload. Replaying a delivery can
	// validate extracted content without retaining a second copy of the archive.
	receipt, err := stage.OpenFile("expanded", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = receipt.Write(ExpandedDigest(x.manifest)); err == nil {
		err = receipt.Sync()
	}
	return errors.Join(err, receipt.Close())
}

func (x *extraction) entry(name string, dir bool, size int64, r io.Reader) error {
	if err := x.ctx.Err(); err != nil {
		return err
	}
	if dir {
		name = strings.TrimSuffix(name, "/")
	}
	if x.scope.transferPath(name) != nil || size < 0 || size > x.remaining || dir && size != 0 {
		return ErrTransferContent
	}
	name = "payload/" + name
	if x.entries[name] {
		return ErrTransferContent
	}
	x.entries[name] = true
	for p := name; p != "payload"; p = path.Dir(p) {
		if x.nodes[p] {
			break
		}
		x.nodes[p] = true
		if len(x.nodes) > maxArchiveEntries {
			return ErrTransferContent
		}
	}
	if dir {
		return x.stage.MkdirAll(name, 0700)
	}
	if err := x.stage.MkdirAll(path.Dir(name), 0700); err != nil {
		return err
	}
	f, err := x.stage.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(transferReader{x.ctx, r}, size+1))
	if err != nil {
		return err
	}
	if n != size {
		return ErrTransferContent
	}
	x.remaining -= size
	x.manifest = append(x.manifest, TransferFile{Path: strings.TrimPrefix(name, "payload/"), Size: size, SHA256: hex.EncodeToString(h.Sum(nil))})
	return f.Sync()
}

func (x *extraction) zip(f *os.File, size int64) error {
	reader := &zipIndexReader{f, maxZipIndex}
	z, err := zip.NewReader(reader, size)
	if err != nil {
		return err
	}
	reader.budget = -1
	if len(z.File) > maxArchiveEntries {
		return ErrTransferContent
	}
	for _, item := range z.File {
		if !item.Mode().IsRegular() && !item.Mode().IsDir() || item.Flags&1 != 0 {
			return ErrTransferContent
		}
		r, err := item.Open()
		if err != nil {
			return err
		}
		err = x.entry(item.Name, item.Mode().IsDir(), int64(item.UncompressedSize64), r)
		if err = errors.Join(err, r.Close()); err != nil {
			return err
		}
	}
	return nil
}

func (x *extraction) tar(f *os.File) error {
	input := bufio.NewReader(f)
	gz, err := gzip.NewReader(input)
	if err != nil {
		return err
	}
	defer gz.Close()
	gz.Multistream(false)
	stream := &io.LimitedReader{R: transferReader{x.ctx, gz}, N: x.remaining + maxTarOverhead}
	tr := tar.NewReader(stream)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir {
			return ErrTransferContent
		}
		if err = x.entry(h.Name, h.Typeflag == tar.TypeDir, h.Size, tr); err != nil {
			return err
		}
	}
	// Force gzip checksum verification and reject a second hidden payload.
	var b [32768]byte
	for {
		n, err := stream.Read(b[:])
		for _, v := range b[:n] {
			if v != 0 {
				return ErrTransferContent
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if _, err = input.Peek(1); !errors.Is(err, io.EOF) || stream.N <= 0 {
		return ErrTransferContent
	}
	return nil
}
