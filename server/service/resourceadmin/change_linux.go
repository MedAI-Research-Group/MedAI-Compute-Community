// Package resourceadmin coordinates catalog edits and whole-resource moves.
package resourceadmin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	lib "github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Message string

func (m Message) Error() string { return string(m) }

func Reason(err error) string {
	var message Message
	var modelMessage lib.Message
	if errors.As(err, &message) {
		return message.Error()
	}
	if errors.As(err, &modelMessage) {
		return modelMessage.Error()
	}
	return errStore.Error()
}

var (
	ErrDenied   = errors.New("无权管理该资源")
	errChanged  = Message("资源已变化，请刷新后重试")
	errBusy     = Message("存在未结束的传输、公开申请或转私有任务，请稍后重试")
	errConflict = Message("目标资源库已有同名资源或同名上传，请先更名")
	errStore    = Message("资源库暂不可用，请稍后重试")
	errAccount  = Message("账号已停用或没有私有资源管理权限")
)

type Change struct {
	VersionID                                                                uint
	Storage                                                                  string
	Action, Visibility, OriginalName, OriginalDescription, Name, Description string
	ID, OwnerID                                                              uint
	VersionIDs                                                               []uint
}

type Owner struct {
	ID       uint   `json:"id"`
	Username string `json:"username"`
	NickName string `json:"nickName"`
}

const accountFields = "id, username, nick_name, enable, authority_id, compute_role, session_version, external_sub, pulse_disabled, local_self_service"

func Owners(ctx context.Context) ([]Owner, error) {
	var rows []system.SysUser
	if global.GVA_DB.WithContext(ctx).Select(accountFields).Where("enable = 1").Order("username").Find(&rows).Error != nil {
		return nil, errStore
	}
	out := []Owner{}
	for _, u := range rows {
		if u.CanUsePersonalTools() {
			out = append(out, Owner{u.ID, u.Username, u.NickName})
		}
	}
	return out, nil
}

func allowed(db *gorm.DB, id uint, admin bool) bool {
	var u system.SysUser
	return id != 0 && db.Select(accountFields).First(&u, id).Error == nil && u.CanUsePersonalTools() && (!admin || u.AuthorityId == system.MedAIAdminAuthority)
}

func catalog(kind string) any {
	if kind == "dataset" {
		return &model.Dataset{}
	}
	return &lib.Model{}
}

type metadata struct {
	ID, OwnerID                   uint
	Visibility, Name, Description string
}

func lookup(tx *gorm.DB, kind string, id uint) (metadata, error) {
	var row metadata
	if id == 0 || (kind != "dataset" && kind != "model") || tx.Model(catalog(kind)).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&row).Error != nil {
		return row, ErrDenied
	}
	return row, nil
}

func (in Change) validEdit() bool {
	return in.Name != "" && utf8.ValidString(in.Name) && strings.TrimSpace(in.Name) == in.Name && utf8.RuneCountInString(in.Name) <= 160 &&
		len(in.Name) <= 255 && !strings.ContainsAny(in.Name, "/\\") && strings.IndexFunc(in.Name, unicode.IsControl) < 0 &&
		utf8.ValidString(in.Description) && len(in.Description) <= 8000 && utf8.RuneCountInString(in.Description) <= 4000 && !strings.ContainsRune(in.Description, 0)
}

// All callers hold the same admission lock as transfer submission. A rename
// must not invalidate an approved transfer or change the subject of a review.
func checkName(tx *gorm.DB, kind string, src metadata, scope string, owner uint, name string, ignoreID uint) error {
	var count int64
	if tx.Model(catalog(kind)).Where("visibility = ? AND owner_id = ? AND name = ? AND id <> ?", scope, owner, name, ignoreID).Count(&count).Error != nil {
		return errStore
	}
	if count != 0 {
		return errConflict
	}
	var jobs []transfer.Record
	if tx.Select("id", "job").Where("state IN ?", []string{"preparing", "pending", "waiting", "running", "paused", "verifying", "failed"}).Find(&jobs).Error != nil {
		return errStore
	}
	for _, row := range jobs {
		j := row.Job
		if j.Kind != kind || (j.State == "failed" && j.ExpiresAt == nil) {
			continue
		}
		if j.Visibility == src.Visibility && (src.OwnerID == 0 || src.OwnerID == j.OwnerID) && (j.Name == src.Name || j.ResourceID == fmt.Sprint(src.ID)) {
			return errBusy
		}
		if j.Visibility == scope && (owner == 0 || owner == j.OwnerID) && j.Name == name {
			return errConflict
		}
	}
	return nil
}

func checkReviews(tx *gorm.DB, kind string, id uint) error {
	q := tx.Model(&model.DatasetReview{}).Where("dataset_id = ?", id)
	if kind == "model" {
		q = tx.Model(&lib.Review{}).Where("model_id = ?", id)
	}
	var count int64
	if q.Where("status IN ?", []string{"pending", "publishing", "failed"}).Count(&count).Error != nil {
		return errStore
	}
	if count != 0 {
		return errBusy
	}
	return nil
}

func Update(ctx context.Context, actor uint, admin bool, kind string, in Change) (Move, error) {
	var job Move
	err := filemanager.WithDatasetMutation(func() error {
		return global.GVA_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			src, err := lookup(tx, kind, in.ID)
			if err != nil || actor == 0 || !((src.Visibility == "public" && src.OwnerID == 0 && admin) || (src.Visibility == "private" && src.OwnerID == actor)) {
				return ErrDenied
			}
			if src.Visibility != in.Visibility || src.Name != in.OriginalName || src.Description != in.OriginalDescription {
				return errChanged
			}
			var active int64
			if tx.Model(&Move{}).Where("kind = ? AND resource_id = ? AND status IN ?", kind, in.ID, activeStates).Count(&active).Error != nil {
				return errStore
			}
			if active != 0 {
				return errBusy
			}
			switch in.Action {
			case "edit":
				if !in.validEdit() {
					return Message("名称不能包含路径或控制字符，最多 160 字、255 字节。简介最多 4000 字、8000 字节。")
				}
				if err = checkReviews(tx, kind, in.ID); err != nil {
					return err
				}
				if err = checkName(tx, kind, src, src.Visibility, src.OwnerID, in.Name, src.ID); err != nil {
					return err
				}
				if tx.Model(catalog(kind)).Where("id = ?", src.ID).Updates(map[string]any{"name": in.Name, "description": in.Description}).Error != nil {
					return errStore
				}
				return nil
			case "private":
				if !admin || src.Visibility != "public" || in.OwnerID == 0 {
					return ErrDenied
				}
				job = Move{ActorID: actor, OwnerID: in.OwnerID, ResourceID: in.ID, Kind: kind, Name: src.Name, Status: queued}
				snap, err := job.inspect(tx, src)
				if err != nil {
					return err
				}
				slices.Sort(in.VersionIDs)
				if !slices.Equal(in.VersionIDs, snap.ids()) {
					return errChanged
				}
				job.Trees, job.Revision = snap.trees, snap.revision()
				if tx.Where("kind = ? AND resource_id = ? AND status = ?", kind, in.ID, failed).Delete(&Move{}).Error != nil || tx.Create(&job).Error != nil {
					return errStore
				}
				return nil
			default:
				return Message("请选择资源操作")
			}
		})
	})
	if err == nil && job.ID != 0 {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	return job, err
}
