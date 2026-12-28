package request

import (
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	jwt "github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// CustomClaims structure
type CustomClaims struct {
	BaseClaims
	BufferTime int64
	jwt.RegisteredClaims
}

// IsSelfServiceMember identifies the explicit grant on a validated session.
// Each operation must also check readiness and ownership.
func (c *CustomClaims) IsSelfServiceMember() bool {
	return c != nil && c.AuthorityId == system.MedAIMemberAuthority && c.ComputeRole == "member" && c.SessionVersion > 0
}

// CanUsePersonalTools never grants access to another account's instances.
// Callers must scope every resource lookup to BaseClaims.ID.
func (c *CustomClaims) CanUsePersonalTools() bool {
	return c != nil && c.BaseClaims.ID != 0 && (c.AuthorityId == system.MedAIAdminAuthority || c.IsSelfServiceMember())
}

// CanManageSSH grants access to personal SSH credentials and connection
// settings. Every instance lookup must still be scoped to the caller.
func (c *CustomClaims) CanManageSSH() bool {
	return c != nil && c.BaseClaims.ID != 0 && (c.AuthorityId == system.MedAIAdminAuthority || c.IsSelfServiceMember())
}

type BaseClaims struct {
	ComputeRole    string
	SessionVersion uint64
	UUID           uuid.UUID
	ID             uint
	Username       string
	NickName       string
	AuthorityId    uint
}
