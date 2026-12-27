package filemanager

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

const TextLimit = 2 << 20
const PreviewLimit = 128 << 10
const UploadLimit = 100 << 20

var (
	ErrTextLimit   = errors.New("只能编辑不超过 2 MiB 的文本文件")
	ErrUploadLimit = errors.New("上传请求超过 100 MiB")
	ErrConflict    = errors.New("文件已被其他操作修改，请重新加载后再保存")
	ErrPreview     = errors.New("预览方式必须为 head 或 tail")
)

type Content struct {
	Entry
	Text      string `json:"content"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
	Preview   string `json:"preview"`
	Writable  bool   `json:"writable"`
}

func (s *Scope) regular(name string) (*os.File, fs.FileInfo, bool, error) {
	handle, info, err := s.resolvePinned(name)
	if err != nil {
		return nil, nil, false, err
	}
	defer handle.Close()
	if !info.Mode().IsRegular() {
		return nil, nil, false, ErrNotFile
	}
	file, err := os.Open(fdPath(handle))
	return file, info, canWrite(handle, false), err
}

func (s *Scope) Raw(name string) (*os.File, Entry, error) {
	name, err := s.normalize(name)
	if err != nil {
		return nil, Entry{}, err
	}
	file, info, _, err := s.regular(name)
	if err != nil {
		return nil, Entry{}, err
	}
	entry := s.entry(name, info)
	if entry.MimeType == "" {
		buf, err := readAt(file, 0, 512)
		if err != nil {
			file.Close()
			return nil, Entry{}, err
		}
		entry.MimeType = http.DetectContentType(buf)
	}
	return file, entry, nil
}

func (s *Scope) Read(name, mode string, writable bool) (Content, error) {
	name, err := s.normalize(name)
	if err != nil {
		return Content{}, err
	}
	if mode == "" {
		mode = "head"
	}
	if mode != "head" && mode != "tail" {
		return Content{}, ErrPreview
	}
	file, info, fileWritable, err := s.regular(name)
	if err != nil {
		return Content{}, err
	}
	defer file.Close()
	result := Content{Entry: s.entry(name, info)}
	size := info.Size()
	partial := size > TextLimit
	length := int(min(size, TextLimit))
	if partial {
		length = PreviewLimit
	}
	head, err := readAt(file, 0, length)
	if err != nil {
		return Content{}, err
	}
	detected := http.DetectContentType(head)
	if result.MimeType == "" {
		result.MimeType = detected
	}
	text := head
	if partial {
		text = sampleText(head, false, true)
		if !isText(text) {
			result.Binary = true
			return result, nil
		}
		// Binary formats can start with a long textual header. Sample the middle
		// and end as well, without scanning multi-gigabyte files during preview.
		middle, err := readAt(file, size/2, 4096)
		if err != nil {
			return Content{}, err
		}
		tail, err := readAt(file, size-PreviewLimit, PreviewLimit)
		if err != nil {
			return Content{}, err
		}
		tail = sampleText(tail, true, false)
		if !isText(sampleText(middle, true, true)) || !isText(tail) {
			result.Binary = true
			return result, nil
		}
		if mode == "tail" {
			text = tail
		}
	}
	result.Binary = !isText(text) || isKnownBinary(result.PreviewKind, detected)
	if result.Binary {
		return result, nil
	}
	result.Text = string(text)
	result.Writable = writable && fileWritable && !partial
	if partial {
		result.Preview = mode
		result.Truncated = true
	}
	return result, nil
}

func isKnownBinary(kind, detected string) bool {
	if kind == "pdf" && detected == "application/pdf" {
		return true
	}
	return strings.HasPrefix(detected, "image/") ||
		strings.HasPrefix(detected, "audio/") ||
		strings.HasPrefix(detected, "video/") ||
		detected == "application/zip" || detected == "application/gzip"
}

func readAt(file *os.File, offset int64, length int) ([]byte, error) {
	buf := make([]byte, length)
	n, err := file.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:n], nil
}

func sampleText(buf []byte, trimStart, trimEnd bool) []byte {
	if trimStart {
		for discarded := 0; len(buf) > 0 && !utf8.RuneStart(buf[0]) && discarded < utf8.UTFMax-1; discarded++ {
			buf = buf[1:]
		}
	}
	if trimEnd {
		last := len(buf) - 1
		for last >= 0 && !utf8.RuneStart(buf[last]) && len(buf)-last < utf8.UTFMax {
			last--
		}
		if last >= 0 && !utf8.FullRune(buf[last:]) {
			buf = buf[:last]
		}
	}
	return buf
}

func isText(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	for _, value := range data {
		switch value {
		case '\n', '\r', '\t', '\f', '\b', '\x1b':
			continue
		}
		if value < 32 || value == 127 {
			return false
		}
	}
	return true
}

func UploadName(name string) (string, error) {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "." || name == ".." || name == "/" || drivePath(name) || strings.ContainsAny(name, "\x00\r\n") {
		return "", ErrPath
	}
	return name, nil
}
