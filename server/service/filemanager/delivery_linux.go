package filemanager

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

// WithDatasetMutation serializes version changes with file operations and mounts.
// The caller owns the lock across storage and database changes.
func WithDatasetMutation(fn func() error) error {
	mutation.Lock()
	defer mutation.Unlock()
	return fn()
}

var ErrTransferContent = errors.New("传输文件内容或清单无效")

type TransferFile struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	Received int64  `json:"received"`
}

// ExpandedDigest covers every relative path, length and hash in lexical order.
func ExpandedDigest(files []TransferFile) []byte {
	slices.SortFunc(files, func(a, b TransferFile) int { return strings.Compare(a.Path, b.Path) })
	h := sha256.New()
	encoder := json.NewEncoder(h)
	for _, f := range files {
		f.Received = 0
		_ = encoder.Encode(f)
	}
	return h.Sum(nil)
}

func (s *Scope) CheckExpandedTransfer(key string, files []TransferFile) error {
	stage, err := s.transferStage(TransferSpec{Key: key}, false)
	if err != nil {
		return err
	}
	defer stage.Close()
	digest, err := stage.ReadFile("expanded")
	if err != nil || !bytes.Equal(digest, ExpandedDigest(files)) {
		return ErrTransferContent
	}
	return nil
}

type TransferSpec struct {
	Key          string
	Destination  string
	Files        []TransferFile
	Folder       bool
	Extract      bool
	ExpandedSize int64
	Library      bool
}

func (s *Scope) checkTransferDestination(t TransferSpec) error {
	dir, leaf, _ := strings.Cut(t.Destination, "/")
	if !t.Library {
		if dir == ".medai-versions" || dir == ".models" {
			return ErrRestricted
		}
		return s.transferPath(t.Destination)
	}
	public := path.Base(s.datasetPath) == "public" && path.Base(path.Dir(s.datasetPath)) == datasetCollections
	private := path.Base(path.Dir(s.datasetPath)) == "private" && path.Base(path.Dir(path.Dir(s.datasetPath))) == datasetCollections
	if !private && !public {
		return ErrRestricted
	}
	switch dir {
	case ".medai-versions":
	case ".models":
		var ok bool
		if leaf, ok = strings.CutPrefix(leaf, "task-"); !ok {
			return ErrPath
		}
	default:
		return ErrPath
	}
	if n, err := strconv.ParseUint(leaf, 10, 64); err != nil || n == 0 || strconv.FormatUint(n, 10) != leaf {
		return ErrPath
	}
	return nil
}

func (s *Scope) transferPath(name string) error {
	if s.host || !fs.ValidPath(name) || name == "." || len(name) > 4095 || strings.Count(name, "/") >= 128 {
		return ErrPath
	}
	if _, err := s.normalize(name); err != nil {
		return err
	}
	// A version payload is isolated from the collection root. Retain model
	// metadata such as .gitattributes, but never expose internal staging.
	if s.datasetPath != "" {
		for _, part := range strings.Split(name, "/") {
			if strings.HasPrefix(part, stagingPrefix) {
				return ErrRestricted
			}
		}
		return nil
	}
	return s.allowed(name)
}

// The instance owns its workspace and can rename even service-owned entries
// inside it. Keep staging alongside the pinned root, outside the bind mount.
// Private collections likewise have a service-controlled parent.
func (s *Scope) transferParent(t TransferSpec) (*os.Root, string, error) {
	id, err := uuid.Parse(t.Key)
	if s.host || err != nil || id == uuid.Nil || id.String() != t.Key {
		return nil, "", ErrPath
	}
	info, err := s.root.Stat(".")
	if err != nil {
		return nil, "", err
	}
	stat := info.Sys().(*syscall.Stat_t)
	name := fmt.Sprintf("%stransfer-%x-%x-%s", stagingPrefix, stat.Dev, stat.Ino, t.Key)
	var parent *os.Root
	if s.workspaceHandle != nil {
		parent, err = os.OpenRoot(fdPath(s.workspaceHandle) + "/..")
	} else {
		parent, err = s.root.OpenRoot(".")
	}
	if err != nil {
		return nil, "", err
	}
	p, err := parent.Stat(".")
	if err != nil || p.Sys().(*syscall.Stat_t).Dev != stat.Dev || int(p.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() || p.Mode().Perm()&0022 != 0 {
		parent.Close()
		return nil, "", ErrRestricted
	}
	return parent, name, nil
}

func syncDir(root *os.Root, name string) error {
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func (s *Scope) transferStage(t TransferSpec, create bool) (*os.Root, error) {
	parent, name, err := s.transferParent(t)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	if create {
		if err = parent.Mkdir(name, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return nil, ErrRestricted
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if create {
		err = s.bindTransferProject(root)
		if err == nil {
			err = syncDir(parent, ".")
		}
		if err != nil {
			root.Close()
			return nil, err
		}
	}
	return root, nil
}

// A sibling does not inherit the destination project. Bind it before
// creating any payload or metadata, including on a retry after a crash.
func (s *Scope) bindTransferProject(stage *os.Root) error {
	f, err := s.root.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	id, inherit, err := InspectProject(f)
	if err != nil {
		return err
	}
	if id == 0 && !inherit {
		return nil
	}
	if !inherit {
		return ErrRestricted
	}
	return (&Scope{root: stage}).BindProject(id, true)
}

func (s *Scope) RemoveTransfer(t TransferSpec) error {
	parent, name, err := s.transferParent(t)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err = parent.RemoveAll(name); err != nil {
		return err
	}
	return syncDir(parent, ".")
}

func (s *Scope) TransferUsage(t TransferSpec) (int64, error) {
	stage, err := s.transferStage(t, false)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer stage.Close()
	usage, err := (&Scope{root: stage}).Usage(context.Background())
	return int64(usage.DiskBytes), err
}

func (s *Scope) TransferExists(t TransferSpec) (bool, error) {
	if err := s.checkTransferDestination(t); err != nil {
		return false, err
	}
	f, err := s.openPinned(t.Destination)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	f.Close()
	return true, nil
}

func (s *Scope) transferInput(t TransferSpec, i int) (string, error) {
	if i < 0 || i >= len(t.Files) || t.Files[i].Size < 0 || t.Folder && t.Extract || !t.Folder && len(t.Files) != 1 || s.transferPath(t.Files[i].Path) != nil || s.checkTransferDestination(t) != nil {
		return "", ErrTransferContent
	}
	if t.Folder {
		return "payload/" + t.Files[i].Path, nil
	}
	if t.Extract {
		return "archive", nil
	}
	return "payload", nil
}

func (s *Scope) WriteTransfer(ctx context.Context, t TransferSpec, index int, offset int64, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name, err := s.transferInput(t, index)
	if err != nil {
		return err
	}
	if offset < 0 || offset > t.Files[index].Size-int64(len(data)) {
		return ErrTransferContent
	}
	stage, err := s.transferStage(t, true)
	if err != nil {
		return err
	}
	defer stage.Close()
	if _, err = stage.Lstat("verified"); err == nil {
		return ErrConflict
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err = stage.MkdirAll(path.Dir(name), 0700); err != nil {
		return err
	}
	flags := os.O_RDWR | unix.O_NOFOLLOW
	if offset == 0 {
		flags |= os.O_CREATE
	}
	f, err := stage.OpenFile(name, flags, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || offset > info.Size() {
		return ErrTransferContent
	}
	// A crash may leave a partial, unacknowledged prefix of this chunk.
	overlap := min(info.Size()-offset, int64(len(data)))
	if overlap > 0 {
		b := make([]byte, overlap)
		if _, err = f.ReadAt(b, offset); err != nil {
			return err
		}
		if !bytes.Equal(b, data[:overlap]) {
			return ErrTransferContent
		}
	}
	if overlap < int64(len(data)) {
		if _, err = f.WriteAt(data[overlap:], offset+overlap); err != nil {
			return err
		}
	}
	if err = f.Sync(); err != nil {
		return err
	}
	for dir := path.Dir(name); ; dir = path.Dir(dir) {
		if err = syncDir(stage, dir); err != nil || dir == "." {
			return err
		}
	}
}

type transferReader struct {
	ctx context.Context
	r   io.Reader
}

func (r transferReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func verifyInput(ctx context.Context, stage *os.Root, name string, want TransferFile) error {
	if want.Size == 0 {
		if err := stage.MkdirAll(path.Dir(name), 0700); err != nil {
			return err
		}
	}
	flags := os.O_RDONLY | unix.O_NOFOLLOW
	if want.Size == 0 {
		flags |= os.O_CREATE
	}
	f, err := stage.OpenFile(name, flags, 0600)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrTransferContent
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != want.Size {
		return ErrTransferContent
	}
	h := sha256.New()
	if _, err = io.Copy(h, transferReader{ctx, f}); err != nil {
		return err
	}
	if !strings.EqualFold(want.SHA256, hex.EncodeToString(h.Sum(nil))) {
		return ErrTransferContent
	}
	return f.Sync()
}

func (s *Scope) VerifyTransfer(ctx context.Context, t TransferSpec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(t.Files) == 0 {
		return ErrTransferContent
	}
	stage, err := s.transferStage(t, true)
	if err != nil {
		return err
	}
	defer stage.Close()
	if err = stage.Remove("verified"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	files := make(map[string]bool, len(t.Files))
	for i, item := range t.Files {
		name, err := s.transferInput(t, i)
		if err != nil || files[name] {
			return ErrTransferContent
		}
		if err = verifyInput(ctx, stage, name, item); err != nil {
			return err
		}
		files[name] = true
	}
	if t.Extract {
		if err = s.extractTransfer(ctx, stage, t, files); err != nil {
			return err
		}
	}
	err = fs.WalkDir(stage.FS(), "payload", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if !d.IsDir() && (!d.Type().IsRegular() || !files[name]) {
			return ErrTransferContent
		}
		if t.Library {
			// Same dedicated supplementary group as instance.datasetReaderGID.
			const readerGID = 999999
			mode := fs.FileMode(0640)
			if d.IsDir() {
				mode = 0750
			}
			if err = stage.Lchown(name, -1, readerGID); err != nil {
				return err
			}
			if err = stage.Chmod(name, mode); err != nil {
				return err
			}
		} else if s.runtimeID != 0 {
			if err = stage.Lchown(name, s.runtimeID, s.runtimeID); err != nil {
				return err
			}
		}
		if d.IsDir() {
			return syncDir(stage, name)
		}
		return nil
	})
	if err != nil {
		return err
	}
	receipt, err := transferReceipt(stage, "payload", t)
	if err != nil {
		return err
	}
	f, err := stage.OpenFile("verified", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(receipt); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return syncDir(stage, ".")
}

func transferReceipt(root *os.Root, name string, t TransferSpec) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	return receiptFor(info, t), nil
}
func receiptFor(info fs.FileInfo, t TransferSpec) []byte {
	stat := info.Sys().(*syscall.Stat_t)
	h := sha256.New()
	enc := json.NewEncoder(h)
	for _, item := range t.Files {
		item.Received = 0
		_ = enc.Encode(item)
	}
	t.Files = nil
	_ = enc.Encode(t)
	return fmt.Appendf(nil, "%x:%x:%x", stat.Dev, stat.Ino, h.Sum(nil))
}

// Create missing ancestors privately so that chown can never target an
// instance-supplied replacement. Resolve each existing ancestor without links.
func (s *Scope) transferDestination(stage *os.Root, dest string) (*os.File, error) {
	parent, err := s.openPinned(".")
	if err != nil {
		return nil, err
	}
	current := "."
	for _, part := range strings.Split(path.Dir(dest), "/") {
		if part == "." {
			break
		}
		current = path.Join(current, part)
		next, e := s.openPinned(current)
		if errors.Is(e, fs.ErrNotExist) {
			e = s.installParent(stage, parent, part)
			if e == nil || errors.Is(e, fs.ErrExist) {
				next, e = s.openPinned(current)
			}
		}
		parent.Close()
		if e != nil {
			return nil, e
		}
		parent = next
	}
	return parent, nil
}

func (s *Scope) installParent(stage *os.Root, parent *os.File, leaf string) error {
	name := "dir-" + uuid.NewString()
	if err := stage.Mkdir(name, 0700); err != nil {
		return err
	}
	defer stage.Remove(name)
	if s.runtimeID != 0 {
		if err := ownDirectory(stage, name, s.runtimeID); err != nil {
			return err
		}
	}
	src, err := stage.Open(".")
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.Open(fdPath(parent))
	if err != nil {
		return err
	}
	defer dst.Close()
	if err = unix.Renameat2(int(src.Fd()), name, int(dst.Fd()), leaf, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	return dst.Sync()
}

// VerifiedDirectory pins a private version payload for a final format check.
func (s *Scope) VerifiedDirectory(t TransferSpec) (*os.Root, error) {
	if !t.Library || s.checkTransferDestination(t) != nil {
		return nil, ErrRestricted
	}
	stage, err := s.transferStage(t, false)
	if err != nil {
		return nil, err
	}
	defer stage.Close()
	verified, err := stage.ReadFile("verified")
	if err != nil {
		return nil, err
	}
	expected, err := transferReceipt(stage, "payload", t)
	if err != nil || !bytes.Equal(verified, expected) {
		return nil, ErrTransferContent
	}
	return stage.OpenRoot("payload")
}

func (s *Scope) PublishTransfer(t TransferSpec) error {
	if err := s.checkTransferDestination(t); err != nil {
		return err
	}
	mutation.Lock()
	defer mutation.Unlock()
	stage, err := s.transferStage(t, false)
	if err != nil {
		return err
	}
	defer stage.Close()
	receipt, err := stage.ReadFile("verified")
	if err != nil {
		return err
	}
	expected, err := transferReceipt(stage, "payload", t)
	if err != nil || !bytes.Equal(expected, receipt) {
		return ErrTransferContent
	}
	src, err := stage.Open(".")
	if err != nil {
		return err
	}
	defer src.Close()
	parent, err := s.transferDestination(stage, t.Destination)
	if err != nil {
		return err
	}
	defer parent.Close()
	dst, err := os.OpenFile(fdPath(parent), unix.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer dst.Close()
	current, err := s.openPinned(path.Dir(t.Destination))
	if err != nil {
		return err
	}
	defer current.Close()
	a, err := current.Stat()
	if err != nil {
		return err
	}
	b, err := dst.Stat()
	if err != nil || !os.SameFile(a, b) {
		return ErrConflict
	}
	err = unix.Renameat2(int(src.Fd()), "payload", int(dst.Fd()), path.Base(t.Destination), unix.RENAME_NOREPLACE)
	if errors.Is(err, fs.ErrExist) {
		return ErrExists
	}
	if err != nil {
		return err
	}
	return errors.Join(dst.Sync(), src.Sync())
}

func (s *Scope) TransferPublished(t TransferSpec) (bool, error) {
	if err := s.checkTransferDestination(t); err != nil {
		return false, err
	}
	stage, err := s.transferStage(t, false)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer stage.Close()
	receipt, err := stage.ReadFile("verified")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err = stage.Lstat("payload"); err == nil {
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	dst, err := s.openPinned(t.Destination)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer dst.Close()
	info, err := dst.Stat()
	if err != nil {
		return false, err
	}
	return bytes.Equal(receipt, receiptFor(info, t)), nil
}
