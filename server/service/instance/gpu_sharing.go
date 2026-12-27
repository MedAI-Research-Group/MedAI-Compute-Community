package instance

import (
	"context"
	"slices"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"gorm.io/gorm"
)

type sharingAccount struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}

type sharingCard struct {
	NodeID       uint       `json:"nodeId"`
	UUID         string     `json:"uuid"`
	Index        int        `json:"index"`
	Name         string     `json:"name"`
	OwnerID      uint       `json:"ownerId"`
	OwnerName    string     `json:"ownerName"`
	State        string     `json:"state"`
	InstanceID   uint       `json:"instanceId,omitempty"`
	BorrowerName string     `json:"borrowerName,omitempty"`
	StartedAt    *time.Time `json:"startedAt,omitempty"`
	ExpiresAt    *time.Time `json:"expiresAt,omitempty"`
}

type sharingView struct {
	Admin       bool                    `json:"admin"`
	Contributor bool                    `json:"contributor"`
	Managed     bool                    `json:"managed"`
	Cards       []sharingCard           `json:"cards"`
	Accounts    []sharingAccount        `json:"accounts,omitempty"`
	Events      []model.GPUSharingEvent `json:"events,omitempty"`
}

func sharingAccounts(db *gorm.DB) ([]sharingAccount, error) {
	var users []system.SysUser
	err := db.Select("id,nick_name,username,enable,external_sub,pulse_disabled,authority_id,compute_role,session_version,local_self_service").Where("authority_id = ? AND compute_role = ?", system.MedAIMemberAuthority, "member").Order("id").Find(&users).Error
	if err != nil {
		return nil, err
	}
	list := make([]sharingAccount, 0, len(users))
	for _, u := range users {
		if u.ComputeAccessEnabled() {
			name := u.NickName
			if name == "" {
				name = u.Username
			}
			list = append(list, sharingAccount{u.ID, name})
		}
	}
	return list, nil
}

func GPUSharing(ctx context.Context, actor uint, admin bool) (sharingView, error) {
	out := sharingView{Admin: admin, Cards: []sharingCard{}}
	db := global.GVA_DB.WithContext(ctx)
	var count int64
	if err := db.Model(&model.GPUOwnership{}).Where("owner_id = ?", actor).Count(&count).Error; err != nil {
		return out, err
	}
	out.Contributor = count > 0
	if !admin && !out.Contributor {
		err := db.Model(&model.GPUOwnership{}).Count(&count).Error
		out.Managed = count > 0
		return out, err
	}
	provisionMu.Lock()
	defer provisionMu.Unlock()
	nodes, err := gpuInventoryLocked(ctx)
	if err != nil {
		return out, err
	}
	if admin {
		if out.Accounts, err = sharingAccounts(db); err != nil {
			return out, err
		}
		if err = db.Order("id DESC").Limit(100).Find(&out.Events).Error; err != nil {
			return out, err
		}
	}
	for _, node := range nodes {
		if node.Count == 0 {
			continue
		}
		owners, holds, err := gpuSharingRows(db, node.ID, gpuNow(ctx))
		if err != nil {
			return out, err
		}
		out.Managed = out.Managed || len(owners) > 0
		var rows []model.GPUAllocation
		if err = db.Where("node_id = ? AND released_at IS NULL", node.ID).Find(&rows).Error; err != nil {
			return out, err
		}
		active := map[string]model.GPUAllocation{}
		for _, a := range rows {
			if _, ok := active[a.Device]; ok {
				a.Pending = true
			}
			active[a.Device] = a
		}
		for _, c := range node.Cards {
			owner, known := owners[c.UUID]
			if !admin && owner.OwnerID != actor {
				continue
			}
			v := sharingCard{NodeID: node.ID, UUID: c.UUID, Index: c.Index, Name: c.Name, OwnerID: owner.OwnerID, State: "unavailable"}
			if i := slices.IndexFunc(out.Accounts, func(a sharingAccount) bool { return a.ID == v.OwnerID }); i >= 0 {
				v.OwnerName = out.Accounts[i].Name
			}
			a, occupied := active[c.UUID]
			hold := holds[c.UUID]
			switch {
			case hold.Status == "pending":
				v.State = "pending"
			case hold.Status == "held":
				v.State = "held"
				v.ExpiresAt = hold.ExpiresAt
			case !known && len(owners) > 0: // no implicit access for unrecognized cards
			case v.OwnerID == 0 && c.State != "allocated":
				v.State = "public"
			case node.Reason != "":
			case c.State == "available" && !occupied:
				v.State = "free"
			case c.State == "allocated" && occupied && !a.Pending && a.InstanceID == c.instanceID && a.InstanceID != 0:
				v.InstanceID = a.InstanceID
				v.StartedAt = &a.StartedAt
				v.State = "self"
				if a.OwnerID != v.OwnerID {
					v.State = "borrowed"
					if v.OwnerID == 0 {
						v.State = "public"
					}
					if err = db.Model(&system.SysUser{}).Select("COALESCE(NULLIF(nick_name, ''), username)").Where("id = ?", a.OwnerID).Scan(&v.BorrowerName).Error; err != nil {
						return out, err
					}
				}
			}
			out.Cards = append(out.Cards, v)
		}
	}
	return out, nil
}
