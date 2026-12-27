package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"gorm.io/gorm"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"unicode"
)

type Grant struct {
	ID        uint           `json:"id" gorm:"primaryKey"`
	OwnerID   uint           `json:"ownerId" gorm:"index"`
	Source    string         `json:"source"`
	Label     string         `json:"label"`
	Profile   string         `json:"profile"`
	Path      string         `json:"path" gorm:"type:text"`
	Binding   string         `json:"-"`
	DeletedAt gorm.DeletedAt `json:"-"`
}

func (Grant) TableName() string { return "transfer_source_grants" }

func sourceAccount(ctx context.Context, id uint) bool {
	var u system.SysUser
	return id != 0 && global.GVA_DB.WithContext(ctx).First(&u, id).Error == nil && u.ComputeAccessEnabled()
}

func Grants(ctx context.Context, owner uint, admin bool) ([]Grant, error) {
	rows := []Grant{}
	db := global.GVA_DB.WithContext(ctx)
	if !admin {
		if !sourceAccount(ctx, owner) {
			return nil, errSource
		}
		db = db.Where("owner_id = ?", owner)
	}
	if db.Order("id").Find(&rows).Error != nil {
		return nil, errSource
	}
	if !admin {
		for i := range rows {
			rows[i].Profile = ""
			rows[i].Path = ""
		}
	}
	return rows, nil
}

var sourceAlias = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$")

func sourcePathOK(name string) bool {
	if name == "" {
		return true
	}
	if len(name) > 4096 || name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".medai-file-") {
			return false
		}
	}
	return true
}

func profileFor(g Grant) (sourceProfile, string, error) {
	var profiles map[string]sourceProfile
	data, err := protectedSourceFile(os.Getenv("MEDAI_TRANSFER_PROFILES"), 1<<20)
	if err != nil || json.Unmarshal(data, &profiles) != nil {
		return sourceProfile{}, "", errProfile
	}
	p, ok := profiles[g.Profile]
	if !ok || p.Source != g.Source || !path.IsAbs(p.Root) || p.Root == "/" || path.Clean(p.Root) != p.Root || !sourcePathOK(g.Path) {
		return sourceProfile{}, "", errProfile
	}
	raw, _ := json.Marshal(p)
	h := sha256.New()
	h.Write(raw)
	if p.Source == "remote" {
		key, err := protectedSourceFile(p.KeyFile, 64<<10)
		if err != nil || p.Manifest == "" {
			return sourceProfile{}, "", errProfile
		}
		h.Write(key)
	}
	binding := hex.EncodeToString(h.Sum(nil))
	if g.Binding != "" && g.Binding != binding {
		return sourceProfile{}, "", errProfile
	}
	return p, binding, nil
}

func GrantSource(ctx context.Context, r Request) (Grant, error) {
	g := Grant{OwnerID: r.OwnerID, Source: r.Source, Profile: r.Profile, Label: strings.TrimSpace(r.Label), Path: r.Path}
	if (g.Source != "server" && g.Source != "remote") || !sourceAlias.MatchString(g.Profile) || g.Label == "" || len(g.Label) > 200 || strings.IndexFunc(g.Label, unicode.IsControl) >= 0 || !sourceAccount(ctx, g.OwnerID) {
		return Grant{}, errSource
	}
	p, binding, err := profileFor(g)
	if err != nil {
		return Grant{}, err
	}
	g.Binding = binding
	s, err := registeredSource(ctx, p, g.Path)
	if err != nil {
		return Grant{}, err
	}
	defer s.Close()
	info, err := s.stat("")
	if err != nil || !info.IsDir() || global.GVA_DB.WithContext(ctx).Create(&g).Error != nil {
		return Grant{}, errSource
	}
	return g, nil
}

// Revocation and the final grant check + rename have a single ordering.
var grantGate sync.RWMutex

func (j *Job) registeredSource() bool { return j.Source == "server" || j.Source == "remote" }

func (j *Job) revoked(ctx context.Context) bool {
	if !j.registeredSource() {
		return false
	}
	var count int64
	err := global.GVA_DB.WithContext(ctx).Model(&Grant{}).Where("id = ? AND owner_id = ? AND source = ?", j.SourceID, j.OwnerID, j.Source).Count(&count).Error
	return err == nil && count == 0
}

func RevokeSource(ctx context.Context, id uint) error {
	if id == 0 {
		return errSource
	}
	grantGate.Lock()
	result := global.GVA_DB.WithContext(ctx).Delete(&Grant{}, id)
	grantGate.Unlock()
	if result.Error != nil || result.RowsAffected != 1 {
		return errSource
	}
	notifyWorker()
	return nil
}
