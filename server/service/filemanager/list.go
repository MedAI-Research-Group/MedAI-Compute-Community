package filemanager

import (
	"cmp"
	"io/fs"
	"mime"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type Entry struct {
	Name        string    `json:"name"`
	Path        string    `json:"path"`
	IsDir       bool      `json:"isDir"`
	Size        int64     `json:"size"`
	ModTime     time.Time `json:"modTime"`
	PreviewKind string    `json:"previewKind"`
	MimeType    string    `json:"mimeType"`
	Readable    bool      `json:"readable"`
}

type Listing struct {
	Root     string  `json:"root"`
	Path     string  `json:"path"`
	Parent   string  `json:"parent"`
	Writable bool    `json:"writable"`
	Entries  []Entry `json:"entries"`
}

func (s *Scope) List(name string, showHidden, writable bool) (Listing, error) {
	name, err := s.normalize(name)
	if err != nil {
		return Listing{}, err
	}
	target, expected, err := s.resolve(name)
	if err != nil {
		return Listing{}, err
	}
	dir, info, err := s.pin(target, expected)
	if err != nil {
		return Listing{}, err
	}
	defer dir.Close()
	if !info.IsDir() {
		return Listing{}, unix.ENOTDIR
	}
	file, err := os.Open(fdPath(dir))
	if err != nil {
		return Listing{}, err
	}
	defer file.Close()
	rows, err := file.ReadDir(-1)
	if err != nil {
		return Listing{}, err
	}
	list := Listing{
		Root: "/data", Path: s.external(name), Parent: s.external(path.Dir(name)),
		Writable: writable && canWrite(dir, true), Entries: make([]Entry, 0, len(rows)),
	}
	if s.host {
		list.Root = "/"
	}
	if s.datasetPath != "" {
		list.Root = "/datasets"
	}
	for _, row := range rows {
		if !showHidden && strings.HasPrefix(row.Name(), ".") {
			continue
		}
		item := path.Join(name, row.Name())
		if s.allowed(item) != nil || s.allowed(path.Join(target, row.Name())) != nil {
			continue
		}
		var pinned *os.File
		child, err := row.Info()
		if row.Type()&os.ModeSymlink != 0 {
			pinned, child, err = s.resolvePinned(item)
		}
		if err == nil && (child.IsDir() || child.Mode().IsRegular()) {
			entry := s.entry(item, child)
			mode := uint32(unix.R_OK)
			if child.IsDir() {
				mode |= unix.X_OK
			}
			if pinned != nil {
				entry.Readable = canAccess(pinned, mode)
			} else {
				entry.Readable = unix.Faccessat(int(dir.Fd()), row.Name(), mode, unix.AT_EACCESS|unix.AT_SYMLINK_NOFOLLOW) == nil
			}
			list.Entries = append(list.Entries, entry)
		}
		if pinned != nil {
			pinned.Close()
		}
	}
	slices.SortFunc(list.Entries, func(a, b Entry) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Name, b.Name))
	})
	return list, nil
}

func (s *Scope) entry(name string, info fs.FileInfo) Entry {
	entry := Entry{Name: path.Base(name), Path: s.external(name), IsDir: info.IsDir(), Size: info.Size(), ModTime: info.ModTime(), Readable: true}
	if !info.IsDir() {
		entry.MimeType = mime.TypeByExtension(strings.ToLower(path.Ext(name)))
		entry.PreviewKind = previewKind(name)
	}
	return entry
}

func previewKind(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".markdown":
		return "markdown"
	case ".csv", ".tsv":
		return "table"
	case ".png", ".jpg", ".jpeg", ".gif", ".bmp", ".webp", ".avif", ".svg", ".ico":
		return "image"
	case ".pdf":
		return "pdf"
	case ".docx":
		return "docx"
	case ".xlsx":
		return "xlsx"
	case ".mp4", ".webm", ".ogv", ".mov":
		return "video"
	case ".mp3", ".wav", ".ogg", ".m4a", ".flac", ".aac":
		return "audio"
	default:
		return "text"
	}
}
