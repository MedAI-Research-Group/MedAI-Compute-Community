package modellibrary

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Application struct {
	VersionID    uint   `json:"versionId"`
	Source       string `json:"source"`
	License      string `json:"license"`
	Purpose      string `json:"purpose"`
	Restrictions string `json:"restrictions"`
}

var (
	activeReviewStates = []string{"pending", "publishing", "failed"}
	errDecision        = Message("审核状态已变化，请刷新后重试")
	errPublication     = Message("公开发布失败，请核对公开配额、文件、模型名称和版本后重试或终止")
)

func Apply(db *gorm.DB, owner uint, in Application) (Review, error) {
	var r Review
	// The source is shown on the public copy. Never infer it from private
	// training metadata or transfer paths. Accept notes from older clients.
	if in.Source == "" {
		in.Source = "私有模型共享"
	}
	for _, s := range []string{in.License, in.Purpose, in.Restrictions} {
		if utf8.RuneCountInString(s) > 2000 {
			return r, Message("授权依据、用途与限制每项最多 2000 字")
		}
	}
	if !validLabel(in.Source, 200) {
		return r, Message("请简述模型来源，最多 200 字")
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		m, v, err := loadVersion(tx, in.VersionID)
		if err != nil || m.Visibility != "private" || owner == 0 || m.OwnerID != owner {
			return ErrDenied
		}
		var n int64
		if err = tx.Model(&Review{}).Where("version_id = ? AND status NOT IN ?", v.ID, []string{"rejected", "terminated", "removed"}).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return Message("此版本已申请公开，请勿重复提交")
		}
		r = Review{OwnerID: owner, ModelID: m.ID, VersionID: v.ID, Name: m.Name, Version: v.Version, Source: in.Source, License: in.License, Purpose: in.Purpose, Restrictions: in.Restrictions, Size: v.Size, Status: "pending"}
		return tx.Create(&r).Error
	})
	return r, err
}

func Reviews(db *gorm.DB) ([]Review, error) {
	rows := []Review{}
	if err := db.Order("id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].Status == "pending" {
			var v Version
			if err := db.Select("files").Where("model_id = ?", rows[i].ModelID).First(&v, rows[i].VersionID).Error; err != nil {
				return nil, err
			}
			rows[i].Files = v.Files
		}
	}
	return rows, nil
}

func reviewed(db *gorm.DB, r Review) (Version, string, error) {
	m, v, err := loadVersion(db, r.VersionID)
	if err != nil || m.OwnerID != r.OwnerID || m.Visibility != "private" || m.ID != r.ModelID || v.Version != r.Version || v.Size != r.Size {
		return Version{}, "", ErrDenied
	}
	dir, err := versionPath(m, v)
	return v, dir, err
}

// The storage controller owns all open review streams. Register a stream
// before the last database check, so a concurrent decision either closes it
// here or is observed by that check. Do not expose os.File.WriteTo.
var reviewStreams sync.Map // *reviewStream -> review ID

type reviewStream struct{ file *os.File }

func (s *reviewStream) Read(p []byte) (int, error) { return s.file.Read(p) }

func (s *reviewStream) Close() error {
	reviewStreams.Delete(s)
	return s.file.Close()
}

func revokeStreams(id uint) {
	reviewStreams.Range(func(key, value any) bool {
		if value == id {
			_ = key.(*reviewStream).Close()
		}
		return true
	})
}

// The reviewer can open a file from the exact approved manifest only while
// a decision is outstanding. The owner directory is never a download root.
func ReviewFile(db *gorm.DB, id uint, name string) (io.ReadCloser, int64, error) {
	var r Review
	if id == 0 || !validRelativePath(name) || db.Where("status = ?", "pending").First(&r, id).Error != nil {
		return nil, 0, ErrDenied
	}
	v, dir, err := reviewed(db, r)
	if err != nil {
		return nil, 0, err
	}
	for _, file := range v.Files {
		if name != file.Path {
			continue
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, 0, ErrContent
		}
		defer root.Close()
		before, err := root.Lstat(name)
		if err != nil || !before.Mode().IsRegular() || before.Size() != file.Size || hasMultipleLinks(before) {
			return nil, 0, ErrContent
		}
		f, err := root.Open(name)
		if err != nil {
			return nil, 0, ErrContent
		}
		info, err := f.Stat()
		stream := &reviewStream{file: f}
		reviewStreams.Store(stream, id)
		if err != nil || !os.SameFile(info, before) || db.Where("status = ?", "pending").First(&r, id).Error != nil {
			stream.Close()
			return nil, 0, ErrDenied
		}
		return stream, info.Size(), nil
	}
	return nil, 0, ErrDenied
}

type PublicSpace func(context.Context, int64, func(context.Context, string) error) error

// A single storage controller owns this filesystem. After process recovery a
// retry of a 'publishing' review can safely replace an interrupted copy.
var publishers [64]sync.Mutex

// Map each allowed decision and current state to its destination. Repeating
// approval after the response was lost must not publish a second copy.
var reviewTransitions = map[string]map[string]string{
	"approve":   {"pending": "publishing", "published": "published"},
	"reject":    {"pending": "rejected"},
	"retry":     {"failed": "publishing", "publishing": "publishing", "published": "published"},
	"terminate": {"failed": "terminated", "publishing": "terminated"},
}

func ValidDecision(action string) bool { return reviewTransitions[action] != nil }

func Decide(ctx context.Context, db *gorm.DB, actor, id uint, action, reason string, space PublicSpace) error {
	if id == 0 || actor == 0 {
		return ErrDenied
	}
	lock := &publishers[id%uint(len(publishers))]
	lock.Lock()
	defer lock.Unlock()
	var r Review
	if db.First(&r, id).Error != nil {
		return ErrDenied
	}
	next := reviewTransitions[action][r.Status]
	switch next {
	case "":
		return errDecision
	case "published":
		return nil
	case "rejected", "terminated":
		reason = strings.TrimSpace(reason)
		if reason == "" || utf8.RuneCountInString(reason) > 2000 {
			return Message("请填写原因，最多 2000 字")
		}
	case "publishing":
		reason = ""
	}
	change := db.Model(&Review{}).Where("id = ? AND status = ?", r.ID, r.Status).Updates(map[string]any{"status": next, "reason": reason, "reviewer_id": actor})
	if change.Error != nil || change.RowsAffected != 1 {
		return errDecision
	}
	revokeStreams(id)
	if next != "publishing" {
		if next == "terminated" {
			cleanUnpublished(r.ID)
		}
		return nil
	}
	if r.Status == "publishing" || r.Status == "failed" {
		// Reclaim an interrupted copy before admission counts its blocks.
		cleanUnpublished(r.ID)
	}
	err := space(ctx, r.Size, func(ctx context.Context, publicRoot string) error { return publish(ctx, db, r, publicRoot) })
	if err != nil {
		db.WithContext(context.WithoutCancel(ctx)).Model(&Review{}).Where("id = ? AND status = ?", r.ID, "publishing").Updates(map[string]any{"status": "failed", "reason": errPublication.Error()})
		return errPublication
	}
	return nil
}

func cleanUnpublished(id uint) {
	root, err := Collection("public", 0)
	if err != nil {
		return
	}
	store := filepath.Join(root, ".models")
	if verifyRoot(store) == nil {
		_ = os.RemoveAll(filepath.Join(store, fmt.Sprintf("review-%d", id)))
	}
}

func publish(ctx context.Context, db *gorm.DB, r Review, root string) error {
	v, src, err := reviewed(db, r)
	if err != nil {
		return err
	}
	if _, err = VerifyDirectory(ctx, src, v.Files); err != nil {
		return ErrContent
	}
	name := fmt.Sprintf("review-%d", r.ID)
	store := filepath.Join(root, ".models")
	if err = os.Mkdir(store, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if verifyRoot(store) != nil {
		return ErrStorage
	}
	dest := filepath.Join(store, name)
	// Only the successful transaction makes this copy visible. Retry can
	// safely discard an incomplete copy left by a crash.
	if err = os.RemoveAll(dest); err != nil {
		return err
	}
	if err = os.Mkdir(dest, 0700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dest)
		}
	}()
	for _, file := range v.Files {
		if err = copyFile(ctx, src, dest, file); err != nil {
			return err
		}
	}
	if _, err = VerifyDirectory(ctx, dest, v.Files); err != nil {
		return err
	}
	if err = grantRead(dest); err != nil {
		return err
	}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var public Model
		q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("visibility = ? AND owner_id = 0 AND name = ?", "public", r.Name).Take(&public)
		if errors.Is(q.Error, gorm.ErrRecordNotFound) {
			public = Model{Visibility: "public", Name: r.Name, OriginID: r.ModelID}
			if e := tx.Create(&public).Error; e != nil {
				return e
			}
		} else if q.Error != nil || public.OriginID != r.ModelID {
			return ErrConflict
		}
		copy := Version{ModelID: public.ID, Version: r.Version, TaskKey: name, Directory: name, Files: v.Files, Size: v.Size, Source: r.Source, ReadyAt: time.Now().UTC()}
		if e := tx.Create(&copy).Error; e != nil {
			return e
		}
		res := tx.Model(&Review{}).Where("id = ? AND status = ?", r.ID, "publishing").Updates(map[string]any{"status": "published", "published_id": copy.ID})
		if res.Error != nil || res.RowsAffected != 1 {
			return errDecision
		}
		return nil
	})
	return err
}

func copyFile(ctx context.Context, src, dst string, file File) error {
	path := filepath.Join(dst, file.Path)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(src, file.Path))
	if err != nil {
		return err
	}
	defer f.Close()
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.CopyN(filemanager.PublicationWriter(ctx, out), contextReader{ctx, f}, file.Size)
	if err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}
