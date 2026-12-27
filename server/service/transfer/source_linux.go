package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"path"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
)

func BindArtifact(ctx context.Context, owner uint, r Request) (string, error) {
	if r.Source != "workspace" || r.SourceID == 0 || r.Run == "" || r.SourcePath != "" {
		return "", errSource
	}
	b, hash, err := instance.TransferArtifactIndex(ctx, owner, r.SourceID, r.Run, r.Digest)
	if err != nil || !sourcePathOK(b.Path) {
		return "", errSource
	}
	return hash, nil
}

func indexedSource(ctx context.Context, owner uint, r Request) (File, io.ReadCloser, error) {
	// Both inspection and submission require the original selection, even if the file digest is unchanged.
	if r.IndexHash == "" {
		return File{}, nil, errSource
	}
	hash, err := BindArtifact(ctx, owner, r)
	if err != nil || hash != r.IndexHash {
		return File{}, nil, errSource
	}
	stream, size, err := instance.TrainingArtifact(ctx, owner, r.Run, r.Digest)
	if err != nil {
		return File{}, nil, errSource
	}
	b, current, err := instance.TransferArtifactIndex(ctx, owner, r.SourceID, r.Run, r.Digest)
	if err != nil || current != hash || size != b.Size {
		stream.Close()
		return File{}, nil, errSource
	}
	return File{Path: b.Path, Size: size, SHA256: b.SHA256}, stream, nil
}

type sourceReader struct {
	ctx     context.Context
	stream  io.ReadCloser
	release func()
}

func (r *sourceReader) Read(b []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, errSource
	}
	n, err := r.stream.Read(b)
	if err != nil && err != io.EOF {
		return n, errSource
	}
	return n, err
}
func (r *sourceReader) Close() error {
	err := r.stream.Close()
	if r.release != nil {
		r.release()
	}
	if err != nil {
		return errSource
	}
	return nil
}

func (s *sourceTree) digest(ctx context.Context, name string, size int64) (string, error) {
	if s.remote != nil {
		h := s.hashes[path.Join(s.prefix, name)]
		if h == "" {
			return "", errSource
		}
		return h, nil
	}
	f, err := s.open(name, 0)
	if err != nil {
		return "", errSource
	}
	defer f.Close()
	h := sha256.New()
	reader := &sourceReader{ctx: ctx, stream: f}
	n, err := io.CopyN(h, reader, size)
	if err != nil || n != size {
		return "", errSource
	}
	var extra [1]byte
	if n, err := reader.Read(extra[:]); n != 0 || err != io.EOF {
		return "", errSource
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func Inspect(ctx context.Context, owner uint, r Request) ([]File, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Hour)
	defer cancel()
	if r.Run != "" {
		file, stream, err := indexedSource(ctx, owner, r)
		if err != nil {
			return nil, false, err
		}
		stream.Close()
		return []File{file}, false, nil
	}
	s, err := resolveSource(ctx, owner, r)
	if err != nil {
		return nil, false, err
	}
	defer s.Close()
	root, err := s.stat(r.SourcePath)
	if err != nil {
		return nil, false, errSource
	}
	files := []File{}
	budget := sourceLimit
	var walk func(string, string, bool, int64, int) error
	walk = func(name, relative string, dir bool, size int64, depth int) error {
		budget--
		if ctx.Err() != nil || budget < 0 || depth > 128 || size < 0 {
			return errSource
		}
		if dir {
			rows, err := s.list(ctx, name, true)
			if err != nil {
				return errSource
			}
			for _, e := range rows {
				if err := walk(path.Join(name, e.Name), path.Join(relative, e.Name), e.IsDir, e.Size, depth+1); err != nil {
					return err
				}
			}
			return nil
		}
		h, err := s.digest(ctx, name, size)
		if err != nil {
			return err
		}
		files = append(files, File{Path: relative, Size: size, SHA256: h})
		return nil
	}
	relative := ""
	if !root.IsDir() {
		relative = path.Base(r.SourcePath)
	}
	if err := walk(r.SourcePath, relative, root.IsDir(), root.Size(), 0); err != nil || len(files) == 0 {
		return nil, false, errSource
	}
	return files, root.IsDir(), nil
}

func OpenSource(ctx context.Context, j *Job, f File) (io.ReadCloser, error) {
	if f.Received < 0 || f.Received > f.Size || f.Path == "" || !sourcePathOK(f.Path) {
		return nil, errSource
	}
	r := j.Request
	if r.Run != "" {
		expected, stream, err := indexedSource(ctx, j.OwnerID, r)
		if err != nil {
			return nil, err
		}
		if expected.Path != f.Path || expected.Size != f.Size || expected.SHA256 != f.SHA256 {
			stream.Close()
			return nil, errSource
		}
		if _, err = io.CopyN(io.Discard, stream, f.Received); err != nil {
			stream.Close()
			return nil, errSource
		}
		return &sourceReader{ctx: ctx, stream: stream}, nil
	}
	s, err := resolveSource(ctx, j.OwnerID, r)
	if err != nil {
		return nil, err
	}
	name := r.SourcePath
	info, err := s.stat(name)
	if err != nil {
		s.Close()
		return nil, errSource
	}
	if info.IsDir() {
		name = path.Join(name, f.Path)
		info, err = s.stat(name)
	} else if path.Base(name) != f.Path {
		s.Close()
		return nil, errSource
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size || s.remote != nil && s.hashes[path.Join(s.prefix, name)] != f.SHA256 {
		s.Close()
		return nil, errSource
	}
	stream, err := s.open(name, f.Received)
	if err != nil {
		s.Close()
		return nil, errSource
	}
	return &sourceReader{ctx: ctx, stream: stream, release: s.Close}, nil
}

func CheckSource(ctx context.Context, j *Job) error {
	files, folder, err := Inspect(ctx, j.OwnerID, j.Request)
	if err != nil || folder != j.Folder || len(files) != len(j.Files) {
		return errSource
	}
	expected := make(map[string]File, len(j.Files))
	for _, f := range j.Files {
		expected[f.Path] = f
	}
	for _, f := range files {
		e, ok := expected[f.Path]
		if !ok || e.Size != f.Size || e.SHA256 != f.SHA256 {
			return errSource
		}
		delete(expected, f.Path)
	}
	return nil
}
