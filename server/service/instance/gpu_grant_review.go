package instance

import (
	"errors"
	"fmt"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"strings"
	"time"
	"unicode/utf8"
)

type GrantRequest struct {
	TeacherID    uint      `json:"teacherId"`
	MemberID     uint      `json:"memberId"`
	Action       string    `json:"action"`
	ID           uint      `json:"id"`
	InstanceID   uint      `json:"instanceId"`
	Name         string    `json:"name"`
	GPU          int64     `json:"gpu"`
	CPU          int64     `json:"cpu"`
	MemoryGiB    int64     `json:"memoryGiB"`
	Purpose      string    `json:"purpose"`
	StartsAt     time.Time `json:"startsAt"`
	EndsAt       time.Time `json:"endsAt"`
	Reason       string    `json:"reason"`
	WorkspaceGiB int64     `json:"workspaceGiB"`
	Preview      string    `json:"preview"`
}

func grantIdentity(db *gorm.DB, id uint, admin bool) error {
	role := system.MedAIMemberAuthority
	if admin {
		role = system.MedAIAdminAuthority
	}
	if !grantAccountEligible(db, id, uint(role)) {
		return errors.New("账号权限已变更，请重新登录")
	}
	return nil
}

func grantTarget(db *gorm.DB, g *model.GPUGrant) error {
	if g.InstanceID != 0 {
		var inst model.Instance
		if db.Where("user_id = ?", g.OwnerID).First(&inst, g.InstanceID).Error != nil {
			return errors.New("请选择自己的有效实例")
		}
		if inst.Name != nil {
			g.Name = *inst.Name
		}
	} else if g.Name == "" || utf8.RuneCountInString(g.Name) > 255 {
		return errors.New("请填写实验名称（最多 255 字）")
	}
	return nil
}

func changeReviewer(tx *gorm.DB, actor uint, admin bool, req GrantRequest) error {
	if !admin || req.TeacherID == 0 || req.MemberID == 0 || req.TeacherID == req.MemberID {
		return errors.New("仅管理员可为不同的教师和成员账号设置审批权限")
	}
	link := model.GPUGrantReviewer{TeacherID: req.TeacherID, MemberID: req.MemberID}
	if req.Action == "grantReviewer" {
		if grantIdentity(tx, req.TeacherID, false) != nil || grantIdentity(tx, req.MemberID, false) != nil {
			return errors.New("请核对教师与成员的有效账号 ID")
		}
		if err := tx.Create(&link).Error; err != nil {
			return errors.New("授权失败，请刷新并检查是否重复授权")
		}
	} else if res := tx.Delete(&link); res.Error != nil || res.RowsAffected != 1 {
		return errors.New("授权已变更，请刷新")
	}
	return tx.Create(&model.GPUGrantEvent{ActorID: actor, Action: req.Action, Reason: fmt.Sprintf("教师 #%d · 成员 #%d", req.TeacherID, req.MemberID)}).Error
}

func ChangeGPUGrant(db *gorm.DB, actor uint, admin bool, req GrantRequest) (model.GPUGrant, error) {
	var g model.GPUGrant
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := grantIdentity(tx, actor, admin); err != nil {
			return err
		}
		if req.Action == "grantReviewer" || req.Action == "revokeReviewer" {
			return changeReviewer(tx, actor, admin, req)
		}
		now := time.Now().UTC()
		reason := strings.TrimSpace(req.Reason)
		if req.Action == "submit" {
			g = model.GPUGrant{OwnerID: actor, InstanceID: req.InstanceID, Name: strings.TrimSpace(req.Name), GPU: req.GPU, CPU: req.CPU, MemoryGiB: req.MemoryGiB, Purpose: strings.TrimSpace(req.Purpose), StartsAt: req.StartsAt.UTC(), EndsAt: req.EndsAt.UTC(), Status: "pending"}
			if g.GPU < 2 || g.CPU < 1 || g.MemoryGiB < 1 || max(g.GPU, g.CPU, g.MemoryGiB) > 1<<31-1 || g.Purpose == "" || utf8.RuneCountInString(g.Purpose) > 1000 || g.StartsAt.IsZero() || !g.EndsAt.After(g.StartsAt) || !g.EndsAt.After(now) {
				return errors.New("请填写有效的多卡规格、用途和起止时间")
			}
			if err := grantTarget(tx, &g); err != nil {
				return err
			}
			if err := tx.Create(&g).Error; err != nil {
				return err
			}
			reason = g.Purpose
		} else {
			if req.ID == 0 || tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&g, req.ID).Error != nil {
				return errors.New("申请不存在")
			}
			prior := g.Status
			switch req.Action {
			case "withdraw":
				if actor != g.OwnerID || prior != "pending" {
					return errors.New("仅可撤回自己的待审申请")
				}
				g.Status = "withdrawn"
				reason = ""
			case "approve", "reject", "revoke":
				if actor == g.OwnerID || reason == "" || utf8.RuneCountInString(reason) > 1000 {
					return errors.New("须由其他审批人填写审批理由（最多 1000 字）")
				}
				if !admin {
					var link model.GPUGrantReviewer
					if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("teacher_id = ? AND member_id = ?", actor, g.OwnerID).First(&link).Error != nil || grantIdentity(tx, g.OwnerID, false) != nil {
						return errors.New("无权审批该申请")
					}
				}
				if req.Action == "revoke" && prior != "approved" || req.Action != "revoke" && prior != "pending" {
					return errors.New("申请状态已更新，请刷新")
				}
				if req.Action == "approve" {
					if !g.EndsAt.After(now) {
						return errors.New("申请已过期")
					}
					if err := grantTarget(tx, &g); err != nil {
						return err
					}
					if !grantAccountEligible(tx.Clauses(clause.Locking{Strength: "UPDATE"}), g.OwnerID, 0) {
						return errors.New("申请人已无权限")
					}
					var count int64
					if err := tx.Model(&model.GPUGrant{}).Where("owner_id=? AND status=? AND starts_at < ? AND ends_at > ?", g.OwnerID, "approved", g.EndsAt, g.StartsAt).Count(&count).Error; err != nil {
						return err
					}
					if count > 0 {
						return errors.New("该账号已有时段重叠的授权，请核实后再审批")
					}
				}
				g.Status = map[string]string{"approve": "approved", "reject": "rejected", "revoke": "revoked"}[req.Action]
				g.ReviewerID = actor
				g.Reason = reason
			default:
				return errors.New("未知操作")
			}
			res := tx.Model(&g).Where("status = ?", prior).Updates(map[string]any{"status": g.Status, "reviewer_id": g.ReviewerID, "reason": g.Reason})
			if res.Error != nil || res.RowsAffected != 1 {
				return errors.New("申请状态已更新，请刷新")
			}
		}
		return tx.Create(&model.GPUGrantEvent{ActorID: actor, GrantID: g.ID, Action: req.Action, Reason: reason}).Error
	})
	return g, err
}
