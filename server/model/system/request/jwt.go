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

type BaseClaims struct {
	ComputeRole    string
	SessionVersion uint64
	UUID           uuid.UUID
	ID             uint
	Username       string
	NickName       string
	AuthorityId    uint
}
