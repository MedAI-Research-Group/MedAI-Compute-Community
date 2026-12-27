package system

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/utils/autocode"
)

// Generated filenames are single components. Validate them before Join can
// normalize away separators or a parent directory.
var codeComponent = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_-]{0,127}$")

func validCodeNames(names ...string) bool {
	for _, name := range names {
		if !codeComponent.MatchString(name) || !filepath.IsLocal(name) {
			return false
		}
	}
	return true
}

type codeTree struct {
	root        *os.Root
	server, web string
}

func openCodeTree() (*codeTree, error) {
	cfg := global.GVA_CONFIG.AutoCode
	if !filepath.IsAbs(cfg.Root) || !filepath.IsLocal(cfg.Server) || !filepath.IsLocal(cfg.Web) ||
		filepath.Clean(cfg.Server) == "." || filepath.Clean(cfg.Web) == "." {
		return nil, fs.ErrInvalid
	}
	root, err := os.OpenRoot(cfg.Root)
	if err != nil {
		return nil, err
	}
	return &codeTree{root, filepath.Clean(cfg.Server), filepath.Clean(cfg.Web)}, nil
}

// Resolve only beneath the server or web tree. os.Root also confines the
// operation if a path is changed between inspection and use.
func (t *codeTree) relative(path string) (string, error) {
	rel, err := filepath.Rel(t.root.Name(), path)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fs.ErrInvalid
	}
	sep := string(filepath.Separator)
	if !strings.HasPrefix(rel, t.server+sep) && !strings.HasPrefix(rel, t.web+sep) {
		return "", fs.ErrInvalid
	}
	current := "."
	for _, part := range strings.Split(rel, sep) {
		current = filepath.Join(current, part)
		entry, err := t.root.Lstat(current)
		if os.IsNotExist(err) {
			break
		}
		if err != nil {
			return "", err
		}
		if entry.Mode()&os.ModeSymlink != 0 {
			return "", fs.ErrInvalid
		}
	}
	return rel, nil
}

func (t *codeTree) readDir(path string) ([]os.DirEntry, error) {
	name, err := t.relative(path)
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(t.root.FS(), filepath.ToSlash(name))
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			return nil, fs.ErrInvalid
		}
	}
	return entries, nil
}

func (t *codeTree) read(path string) ([]byte, error) {
	name, err := t.relative(path)
	if err != nil {
		return nil, err
	}
	return t.root.ReadFile(name)
}

func (t *codeTree) parse(path string) (*template.Template, error) {
	raw, err := t.read(path)
	if err != nil {
		return nil, err
	}
	return template.New(filepath.Base(path)).Funcs(autocode.GetTemplateFuncMap()).Parse(string(raw))
}

func (t *codeTree) stat(path string) (os.FileInfo, error) {
	name, err := t.relative(path)
	if err != nil {
		return nil, err
	}
	return t.root.Stat(name)
}

func (t *codeTree) openOutput(path string, flags int) (*os.File, error) {
	name, err := t.relative(path)
	if err != nil {
		return nil, err
	}
	if flags&os.O_CREATE != 0 {
		if err = t.root.MkdirAll(filepath.Dir(name), 0750); err != nil {
			return nil, err
		}
	}
	return t.root.OpenFile(name, flags, 0640)
}

func (t *codeTree) write(path string, data []byte, create bool) error {
	flags := os.O_WRONLY | os.O_TRUNC
	if create {
		flags |= os.O_CREATE
	}
	f, err := t.openOutput(path, flags)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
