package resourceadmin

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/audit"
	"github.com/flipped-aurora/gin-vue-admin/server/service/datasetlibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	lib "github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	queued  = "queued"
	copying = "copying"
	discard = "discard"
	cleanup = "cleanup"
	failed  = "failed"
	done    = "done"
)

var activeStates = []string{queued, copying, discard, cleanup}
var wake = make(chan struct{}, 1)
var openTarget = instance.TransferTarget
var reserveSpace = transfer.WithPrivateSpace

// Only copying owns private staging. The catalog transaction changes this to
// cleanup, which can only unlink public files. Recovery never guesses which
// side committed, even when a database connection drops during commit.
type Move struct {
	ID                   uint                      `json:"id"`
	ActorID              uint                      `json:"-"`
	OwnerID              uint                      `json:"ownerId"`
	Kind                 string                    `json:"kind" gorm:"size:12;index:resource_move"`
	ResourceID           uint                      `json:"resourceId" gorm:"index:resource_move"`
	Name                 string                    `json:"-" gorm:"size:160"`
	Status               string                    `json:"status" gorm:"size:16;index"`
	Reason               string                    `json:"reason,omitempty"`
	Revision             string                    `json:"-" gorm:"size:64"`
	Trees                []filemanager.LibraryTree `json:"-" gorm:"serializer:json;type:text"`
	CreatedAt, UpdatedAt time.Time                 `json:"-"`
}

func (Move) TableName() string { return "library_private_moves" }

func List(ctx context.Context) ([]Move, error) {
	rows := []Move{}
	if global.GVA_DB.WithContext(ctx).Omit("Trees").Where("status <> ?", done).Find(&rows).Error != nil {
		return nil, errStore
	}
	return rows, nil
}

type snapshot struct {
	trees     []filemanager.LibraryTree
	manifests [][]model.DatasetFile
	size      int64
}

func (s snapshot) ids() []uint {
	ids := make([]uint, len(s.trees))
	for i, t := range s.trees {
		ids[i] = t.ID
	}
	return ids
}
func (s snapshot) revision() string {
	h := sha256.New()
	_ = json.NewEncoder(h).Encode(s.trees)
	_ = json.NewEncoder(h).Encode(s.manifests)
	return fmt.Sprintf("%x", h.Sum(nil))
}
func (s *snapshot) add(t filemanager.LibraryTree, files []model.DatasetFile, size int64) error {
	if t.ID == 0 || len(files) == 0 || size < 0 || size > math.MaxInt64-s.size {
		return errChanged
	}
	for _, f := range files {
		if f.Size < 0 || f.Size > size || f.SHA256 == "" {
			return errChanged
		}
		size -= f.Size
		s.size += f.Size
	}
	if size != 0 {
		return errChanged
	}
	s.trees = append(s.trees, t)
	s.manifests = append(s.manifests, files)
	return nil
}

func (m Move) inspect(tx *gorm.DB, src metadata) (snapshot, error) {
	var s snapshot
	if src.Visibility != "public" || src.OwnerID != 0 || src.Name != m.Name {
		return s, errChanged
	}
	if !allowed(tx, m.ActorID, true) || !allowed(tx, m.OwnerID, false) {
		return s, errAccount
	}
	if err := checkName(tx, m.Kind, src, "private", m.OwnerID, m.Name, 0); err != nil {
		return s, err
	}
	if err := checkReviews(tx, m.Kind, src.ID); err != nil {
		return s, err
	}
	q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Order("id")
	if m.Kind == "dataset" {
		var versions []model.DatasetVersion
		if q.Where("dataset_id = ?", src.ID).Find(&versions).Error != nil {
			return s, errStore
		}
		for _, v := range versions {
			if v.StorageMove != "" || v.Storage == "ssd" {
				return s, Message("请先将所有版本移回 HDD，再转为私有")
			}
			if v.InPlacePath != "" {
				return s, Message("原地登记的数据集不能转为私有")
			}
			if v.Visibility != model.DatasetPublic || v.OwnerID != 0 || len(v.Manifest) != v.FileCount {
				return s, errChanged
			}
			if err := s.add(filemanager.LibraryTree{ID: v.ID}, v.Manifest, v.Size); err != nil {
				return s, err
			}
		}
		viewer := datasetlibrary.Viewer{ID: m.ActorID, Admin: true}
		if viewer.CheckPublicMove(tx, src.ID) != nil {
			return s, Message("请先解除数据集挂载并完成相关传输和审核")
		}
	} else {
		var versions []lib.Version
		if q.Where("model_id = ?", src.ID).Find(&versions).Error != nil {
			return s, errStore
		}
		for _, v := range versions {
			if v.Directory != v.TaskKey || !filemanager.ValidModelDirectory(v.Directory) || v.Training != nil {
				return s, errChanged
			}
			files := make([]model.DatasetFile, len(v.Files))
			for i, f := range v.Files {
				files[i] = model.DatasetFile{Path: f.Path, Size: f.Size, SHA256: f.SHA256}
			}
			slices.SortFunc(files, func(a, b model.DatasetFile) int { return strings.Compare(a.Path, b.Path) })
			if err := s.add(filemanager.LibraryTree{ID: v.ID, ModelDir: v.Directory}, files, v.Size); err != nil {
				return s, err
			}
		}
		if err := lib.CheckPublicMove(tx, s.ids()); err != nil {
			return s, err
		}
	}
	if len(s.trees) == 0 {
		return s, errChanged
	}
	return s, nil
}

func (m Move) check(tx *gorm.DB) (snapshot, error) {
	src, err := lookup(tx, m.Kind, m.ResourceID)
	if err != nil {
		return snapshot{}, errChanged
	}
	s, err := m.inspect(tx, src)
	if err == nil && (s.revision() != m.Revision || !slices.Equal(m.Trees, s.trees)) {
		err = errChanged
	}
	return s, err
}

func (m Move) commit(tx *gorm.DB) error {
	s, err := m.check(tx)
	if err != nil {
		return err
	}
	ids := s.ids()
	if m.Kind == "dataset" {
		r := tx.Model(&model.DatasetVersion{}).Where("dataset_id = ? AND id IN ? AND visibility = ? AND owner_id = 0", m.ResourceID, ids, "public").Updates(map[string]any{"owner_id": m.OwnerID, "visibility": "private"})
		if r.Error != nil || r.RowsAffected != int64(len(ids)) {
			return errChanged
		}
		if tx.Model(&model.DatasetReview{}).Where("public_version_id IN ? AND status = ?", ids, "approved").Update("status", "removed").Error != nil {
			return errStore
		}
	} else if tx.Model(&lib.Review{}).Where("published_id IN ? AND status = ?", ids, "published").Update("status", "removed").Error != nil {
		return errStore
	}
	r := tx.Model(catalog(m.Kind)).Where("id = ? AND visibility = ? AND owner_id = 0", m.ResourceID, "public").Updates(map[string]any{"visibility": "private", "owner_id": m.OwnerID, "origin_id": 0})
	if r.Error != nil || r.RowsAffected != 1 {
		return errChanged
	}
	if !m.transition(tx, cleanup, "") {
		return errStore
	}
	return audit.RecordSystemTx(tx, m.event("success"))
}

func (m Move) event(result string) system.ComputeEvent {
	return system.ComputeEvent{Action: m.Kind + ".private", Policy: "library.v1", Target: fmt.Sprintf("%s/%d", m.Kind, m.ResourceID), OwnerID: m.OwnerID, Result: result}
}

func (m Move) transition(db *gorm.DB, next, reason string) bool {
	r := db.Model(&Move{}).Where("id = ? AND status = ?", m.ID, m.Status).Updates(map[string]any{"status": next, "reason": reason})
	return r.Error == nil && r.RowsAffected == 1
}

func (m Move) clear(scope *filemanager.Scope) error {
	for _, t := range m.Trees {
		if err := scope.RemoveMoveTree(t); err != nil {
			return err
		}
	}
	return nil
}

func (m *Move) run(ctx context.Context, db *gorm.DB) error {
	var s snapshot
	err := filemanager.WithDatasetMutation(func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			var err error
			s, err = m.check(tx)
			return err
		})
	})
	if err != nil {
		return err
	}
	src, err := filemanager.OpenDatasets(model.DatasetPublic, 0, false)
	if err != nil {
		return errStore
	}
	defer src.Close()
	dst, err := openTarget(ctx, "private", m.OwnerID, 0)
	if err != nil {
		return Message("无法打开接收账号的私有库，请检查账号和存储配额")
	}
	defer dst.Close()
	if m.Status == queued {
		for _, t := range m.Trees {
			if dst.CheckPrivateSlot(t) != nil {
				return Message("私有库目标目录已存在或不可用，未覆盖已有文件")
			}
		}
		if !m.transition(db, copying, "") {
			return errStore
		}
		m.Status = copying
	} else if m.clear(dst) != nil {
		return errStore
	}
	err = reserveSpace(ctx, m.OwnerID, s.size, func(ctx context.Context) error {
		for i, t := range m.Trees {
			if err := dst.CopyPublicTree(ctx, src, t, s.manifests[i]); err != nil {
				return Message("复制或校验失败，请检查文件清单和存储权限")
			}
		}
		return nil
	})
	if err != nil {
		var msg Message
		if errors.As(err, &msg) {
			return msg
		}
		return Message("接收账号配额或磁盘剩余空间不足，请检查其他任务的预留")
	}
	return filemanager.WithDatasetMutation(func() error { return db.Transaction(m.commit) })
}

func process(ctx context.Context, db *gorm.DB, m Move) {
	if m.Status == queued || m.Status == copying {
		err := m.run(ctx, db)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			m.Status = cleanup
		} else {
			next := failed
			if m.Status == copying {
				next = discard
			}
			reason := Reason(err)
			if !m.transition(db, next, reason) {
				return
			}
			_ = audit.RecordSystem(m.event("failure"))
			m.Status, m.Reason = next, reason
		}
	}
	if m.Status != cleanup && m.Status != discard {
		return
	}
	scope, owner, next := model.DatasetPublic, uint(0), done
	if m.Status == discard {
		scope, owner, next = model.DatasetPrivate, m.OwnerID, failed
	}
	root, err := filemanager.OpenDatasets(scope, owner, false)
	if err != nil {
		return
	}
	defer root.Close()
	if m.clear(root) == nil {
		m.transition(db, next, m.Reason)
	}
}

// The storage controller has a single consumer. A restart replays outstanding
// copies and retries cleanup independently of the administrator's session.
func Run(ctx context.Context) {
	go runStorage(ctx)
	go runDuplicateSchedule(ctx)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		db := global.GVA_DB.WithContext(ctx)
		var rows []Move
		if db.Where("status IN ?", activeStates).Order("id").Find(&rows).Error == nil {
			for _, m := range rows {
				if ctx.Err() != nil {
					return
				}
				process(ctx, db, m)
			}
		}
		select {
		case <-wake:
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}
