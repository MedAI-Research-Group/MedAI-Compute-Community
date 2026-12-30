// Package devcomponents caches official Linux x64 archives for authenticated
// Remote-SSH bootstrap sessions. It never serves files over HTTP.
package devcomponents

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"
)

const Limit = 6
const Lifetime = 60 * 24 * time.Hour

var Default = &Cache{}
var revision = regexp.MustCompile("^[a-f0-9]{40}$")
var staging = regexp.MustCompile(`^\.fetch-[0-9]+$`)

func Valid(id string) bool { return revision.MatchString(id) }

type Entry struct {
	Commit   string    `json:"commit"`
	Version  string    `json:"version"`
	State    string    `json:"state"`
	Bytes    int64     `json:"bytes"`
	LastUsed time.Time `json:"lastUsed"`
	Users    int       `json:"users"`
	Active   int       `json:"active"`
}
type manifest struct {
	Commit   string
	Version  string
	SHA256   [2]string
	Owners   []uint
	LastUsed time.Time
}
type item struct {
	Entry
	meta manifest
	done chan struct{}
}
type Cache struct {
	mu        sync.Mutex
	root      string
	entries   map[string]*item
	nextFetch time.Time
	fetch     func(context.Context, string, string) (manifest, int64, error)
}
type Status struct {
	Enabled  bool    `json:"enabled"`
	Limit    int     `json:"limit"`
	Versions []Entry `json:"versions"`
}

func (c *Cache) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := Status{Enabled: c.root != "", Limit: Limit, Versions: []Entry{}}
	for _, e := range c.entries {
		s.Versions = append(s.Versions, e.Entry)
	}
	slices.SortFunc(s.Versions, func(a, b Entry) int { return b.LastUsed.Compare(a.LastUsed) })
	return s
}
func (c *Cache) Enabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.root != ""
}

// Start is called once before the SSH listener is published. The directory
// is private to the service account and outside workspaces and release backups.
func (c *Cache) Start(root string) error {
	if root == "" {
		return nil
	}
	st, err := os.Lstat(root)
	if err != nil || !filepath.IsAbs(root) || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return errors.New("private component directory required")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.root != "" {
		return nil
	}
	dirs, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	c.root = root
	c.entries = make(map[string]*item)
	c.fetch = download
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		id := d.Name()
		if staging.MatchString(id) {
			// Unpublished temporary download left by an interrupted process.
			_ = os.RemoveAll(filepath.Join(root, id))
			continue
		}
		if !Valid(id) {
			continue
		}
		path := filepath.Join(root, id)
		e := &item{Entry: Entry{Commit: id, State: "failed", LastUsed: time.Now().UTC()}}
		raw, err := os.ReadFile(filepath.Join(path, "meta.json"))
		if err != nil || json.Unmarshal(raw, &e.meta) != nil || e.meta.Commit != id {
			continue
		}
		c.entries[id] = e
		e.Version = e.meta.Version
		e.LastUsed = e.meta.LastUsed
		e.Users = len(e.meta.Owners)
		e.State = "ready"
		for _, name := range archives {
			f, err := os.Lstat(filepath.Join(path, name))
			if err != nil || !f.Mode().IsRegular() {
				e.State = "failed"
				break
			}
			e.Bytes += f.Size()
		}
	}
	c.prune(time.Now(), Limit)
	go func() {
		for t := range time.Tick(24 * time.Hour) {
			c.mu.Lock()
			c.prune(t, Limit)
			c.mu.Unlock()
		}
	}()
	return nil
}

func (c *Cache) remove(e *item) error {
	if e.Active != 0 || e.done != nil {
		return errors.New("版本正在使用，请稍后重试")
	}
	if err := os.RemoveAll(filepath.Join(c.root, e.Commit)); err != nil {
		return errors.New("缓存清理失败")
	}
	delete(c.entries, e.Commit)
	return nil
}

func (c *Cache) Delete(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[id]
	if e == nil {
		return errors.New("缓存版本不存在")
	}
	return c.remove(e)
}

func (c *Cache) prune(now time.Time, limit int) {
	for {
		var victim *item
		for _, e := range c.entries {
			if e.Active > 0 || e.done != nil {
				continue
			}
			if victim == nil || e.LastUsed.Before(victim.LastUsed) {
				victim = e
			}
		}
		if victim == nil || (len(c.entries) <= limit && now.Sub(victim.LastUsed) < Lifetime) || c.remove(victim) != nil {
			return
		}
	}
}

func save(path string, m manifest) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(path, "meta.tmp"), b, 0600); err != nil {
		return err
	}
	return os.Rename(filepath.Join(path, "meta.tmp"), filepath.Join(path, "meta.json"))
}

// Only one cold download is allowed. Failed lookups cannot evict good releases.
func (c *Cache) prepare(id string, admin bool) (<-chan struct{}, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.root == "" || !Valid(id) {
		return nil, errors.New("缓存未启用或提交号无效")
	}
	now := time.Now().UTC()
	if e := c.entries[id]; e != nil {
		if e.done != nil || e.State == "ready" {
			return e.done, nil
		}
		if !admin && now.Sub(e.LastUsed) < 10*time.Minute {
			return nil, errors.New("该版本下载失败，请稍后重试")
		}
		if err := c.remove(e); err != nil {
			return nil, err
		}
	}
	if !admin && now.Before(c.nextFetch) {
		return nil, errors.New("请稍后重试")
	}
	for _, e := range c.entries {
		if e.done != nil {
			return nil, errors.New("另一版本正在下载，请稍后重试")
		}
		if e.State == "failed" && e.Active == 0 {
			_ = c.remove(e)
		}
	}
	c.nextFetch = now.Add(time.Minute)
	e := &item{Entry: Entry{State: "downloading", Commit: id, LastUsed: now}, done: make(chan struct{})}
	c.entries[id] = e
	go c.fill(e)
	return e.done, nil
}

func (c *Cache) Warm(id string) error { _, err := c.prepare(id, true); return err }

func (c *Cache) fill(e *item) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	stage, err := os.MkdirTemp(c.root, ".fetch-")
	var m manifest
	var size int64
	if err == nil {
		defer os.RemoveAll(stage)
		m, size, err = c.fetch(ctx, stage, e.Commit)
		if err == nil {
			m.LastUsed = time.Now().UTC()
			err = save(stage, m)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	done := e.done
	defer close(done)
	e.done = nil
	e.State = "failed"
	e.LastUsed = time.Now().UTC()
	if err != nil {
		return
	}
	if err = os.Rename(stage, filepath.Join(c.root, e.Commit)); err != nil {
		return
	}
	e.meta = m
	e.Version = m.Version
	e.State = "ready"
	e.Bytes = size
	c.prune(time.Now(), Limit)
}

func (c *Cache) Used(id string, owner uint) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[id]
	if e == nil || e.State != "ready" {
		return
	}
	if !slices.Contains(e.meta.Owners, owner) {
		e.meta.Owners = append(e.meta.Owners, owner)
		e.Users = len(e.meta.Owners)
	} else if time.Since(e.LastUsed) < time.Hour {
		return
	}
	e.LastUsed = time.Now().UTC()
	e.meta.LastUsed = e.LastUsed
	_ = save(filepath.Join(c.root, id), e.meta)
}

// WithBundle holds a lease through validation and transfer. Failed installs
// do not count as users. Individual workspace data is never deleted here.
func (c *Cache) WithBundle(ctx context.Context, id string, owner uint, install func([2]string) error) error {
	done, err := c.prepare(id, false)
	if err != nil {
		return err
	}
	if done != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
	}
	c.mu.Lock()
	e := c.entries[id]
	if e == nil || e.State != "ready" {
		c.mu.Unlock()
		return errors.New("组件不可用")
	}
	e.Active++
	path := filepath.Join(c.root, id)
	sums := e.meta.SHA256
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		e.Active--
	}()
	var files [2]string
	for i, name := range archives {
		files[i] = filepath.Join(path, name)
		if !matches(files[i], sums[i]) {
			c.mu.Lock()
			e.State = "failed"
			c.mu.Unlock()
			err = errors.New("缓存校验失败")
			return err
		}
	}
	if err = ctx.Err(); err == nil {
		err = install(files)
	}
	if err == nil {
		c.Used(id, owner)
	}
	return err
}
