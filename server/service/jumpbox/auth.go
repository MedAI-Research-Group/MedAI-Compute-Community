package jumpbox

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	instances "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
)

var instanceUsername = regexp.MustCompile(`^inst-([1-9][0-9]*)(-[0-9a-f]{32})?$`)

const targetInstanceIDKey = "targetInstanceId"

func targetID(name string) uint {
	m := instanceUsername.FindStringSubmatch(name)
	if m == nil {
		return 0
	}
	n, err := utils.ParseComputeID(m[1])
	if err != nil {
		return 0
	}
	return n
}

func serverConfig(signer ssh.Signer) *ssh.ServerConfig {
	config := &ssh.ServerConfig{
		MaxAuthTries: 6, PublicKeyCallback: publicKeyAuth, VerifiedPublicKeyCallback: signedKeyAuth,
		PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if id := uploadID(meta.User()); id != 0 {
				return loginUpload(meta, id, password)
			}
			id := targetID(meta.User())
			if id == 0 {
				return nil, ssh.ErrNoAuth
			}
			return finishLogin(meta, &ssh.Permissions{Extensions: map[string]string{
				targetInstanceIDKey: fmt.Sprint(id), "mode": instance.SSHAuthPassword,
			}}, password)
		},
	}
	config.AddHostKey(signer)
	return config
}

// An unsigned offer is not an identity. Defer account checks and attributed
// events to VerifiedPublicKeyCallback, after signature verification.
func publicKeyAuth(conn ssh.ConnMetadata, pub ssh.PublicKey) (*ssh.Permissions, error) {
	id := targetID(conn.User())
	var row instance.Instance
	var key instance.SSHKey
	fp := ssh.FingerprintSHA256(pub)
	if id == 0 || global.GVA_DB.Select("ssh_auth_mode").First(&row, id).Error != nil {
		return nil, ssh.ErrNoAuth
	}
	mode := instance.EffectiveSSHAuthMode(row.SshAuthMode)
	if (mode != instance.SSHAuthKey && mode != instance.SSHAuthBoth) ||
		global.GVA_DB.Where("fingerprint = ?", fp).Limit(1).Find(&key).Error != nil || key.Fingerprint != fp {
		return nil, ssh.ErrNoAuth
	}
	return &ssh.Permissions{Extensions: map[string]string{
		"userId": fmt.Sprint(key.OwnerID), "authorityId": fmt.Sprint(key.AuthorityID),
		"keyId": fmt.Sprint(key.ID), "fingerprint": fp, targetInstanceIDKey: fmt.Sprint(id), "mode": mode,
	}}, nil
}

func signedKeyAuth(conn ssh.ConnMetadata, _ ssh.PublicKey, p *ssh.Permissions, _ string) (*ssh.Permissions, error) {
	if p.Extensions["mode"] == instance.SSHAuthKey {
		return finishLogin(conn, p, nil)
	}
	name := conn.User()
	return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{
		PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if meta.User() != name {
				return nil, ssh.ErrNoAuth
			}
			return finishLogin(meta, p, password)
		},
	}}
}

func finishLogin(conn ssh.ConnMetadata, p *ssh.Permissions, password []byte) (*ssh.Permissions, error) {
	id := number(p, targetInstanceIDKey)
	if id == 0 || id != targetID(conn.User()) {
		return nil, ssh.ErrNoAuth
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	mode := p.Extensions["mode"]
	if mode != instance.SSHAuthKey {
		release, ok := passwordLimits.reserve(conn.RemoteAddr(), id, time.Now())
		if !ok {
			recordSSH(p, "ssh.login", "denied", "rate_limited")
			return nil, ssh.ErrNoAuth
		}
		// Verify locally before contacting Pulse or inspecting a container.
		var row instance.Instance
		if global.GVA_DB.WithContext(ctx).Select("user_id", "ssh_auth_mode", "ssh_password_hash").First(&row, id).Error != nil ||
			instance.EffectiveSSHAuthMode(row.SshAuthMode) != mode || row.UserId == nil || *row.UserId <= 0 ||
			!utils.CheckInstanceSSHPassword(row.SshPasswordHash, password) {
			recordSSH(p, "ssh.login", "denied", "invalid_credentials_or_access")
			return nil, ssh.ErrNoAuth
		}
		release()
		if mode == instance.SSHAuthPassword {
			p.Extensions["userId"] = fmt.Sprint(*row.UserId)
		}
		p.Extensions["passwordVersion"] = fmt.Sprintf("%x", sha256.Sum256([]byte(row.SshPasswordHash)))
	}
	inst, err := authorizedInstance(ctx, p)
	if err != nil {
		recordSSH(p, "ssh.login", "denied", "invalid_credentials_or_access")
		return nil, ssh.ErrNoAuth
	}
	if conn.User() != fmt.Sprintf("inst-%d", id) {
		p.Extensions["project"] = conn.User()
	}
	cli, err := runningClient(ctx, inst, p)
	if err != nil {
		recordSSH(p, "ssh.login", "denied", "instance_unavailable")
		return nil, ssh.ErrNoAuth
	}
	cli.Close()
	p.Extensions["binding"] = binding(inst)
	return p, nil
}

func binding(inst instance.Instance) string {
	return fmt.Sprintf("%d/%s/%d/%s/%x", *inst.NodeId, *inst.ContainerId, inst.SshAuthVersion, instance.EffectiveSSHAuthMode(inst.SshAuthMode), sha256.Sum256([]byte(inst.SshPasswordHash)))
}

func number(p *ssh.Permissions, field string) uint {
	if p == nil {
		return 0
	}
	n, err := strconv.ParseUint(p.Extensions[field], 10, strconv.IntSize)
	if err != nil {
		return 0
	}
	return uint(n)
}

func GetUserFromPermissions(p *ssh.Permissions) (uint, uint, string) {
	if p == nil {
		return 0, 0, ""
	}
	return number(p, "userId"), number(p, "authorityId"), p.Extensions["username"]
}

func authorizedInstance(ctx context.Context, p *ssh.Permissions) (instance.Instance, error) {
	var inst instance.Instance
	db := global.GVA_DB.WithContext(ctx)
	id, authority, _ := GetUserFromPermissions(p)
	target := number(p, targetInstanceIDKey)
	mode := p.Extensions["mode"]
	if id == 0 || target == 0 {
		return inst, ssh.ErrNoAuth
	}
	query := db.Where("user_id = ?", id)
	var grant string
	switch mode {
	case instance.SSHAuthPassword:
		var account system.SysUser
		if db.First(&account, id).Error != nil || account.UUID == uuid.Nil {
			return inst, ssh.ErrNoAuth
		}
		if account.ExternalSub != nil && utils.ReconcileComputeGrant(ctx, &account) != nil {
			return inst, ssh.ErrNoAuth
		}
		if !account.ComputeAccessEnabled() || (account.AuthorityId != system.MedAIAdminAuthority &&
			(account.AuthorityId != system.MedAIMemberAuthority || account.ComputeRole != "member" || account.SessionVersion == 0)) {
			return inst, ssh.ErrNoAuth
		}
		grant = fmt.Sprintf("%s/%d", account.UUID, account.SessionVersion)
		if p.Extensions["binding"] == "" {
			p.Extensions["authorityId"] = fmt.Sprint(account.AuthorityId)
		} else if account.AuthorityId != authority {
			return inst, ssh.ErrNoAuth
		}
	case instance.SSHAuthBoth, instance.SSHAuthKey:
		var key instance.SSHKey
		keyID := number(p, "keyId")
		if keyID == 0 || db.First(&key, keyID).Error != nil || key.OwnerID != id ||
			key.AuthorityID != authority || key.Fingerprint != p.Extensions["fingerprint"] || key.AccountUUID == uuid.Nil {
			return inst, ssh.ErrNoAuth
		}
		claims := request.CustomClaims{BaseClaims: request.BaseClaims{
			ID: id, UUID: key.AccountUUID, AuthorityId: authority, ComputeRole: key.ComputeRole, SessionVersion: key.SessionVersion,
		}}
		if !claims.CanManageSSH() {
			return inst, ssh.ErrNoAuth
		}
		// Only explicitly granted keys can follow a linked account across session
		// rotations. Keep the registration's role ceiling and pin each connection
		// to the grant observed during its signed handshake.
		if claims.IsSelfServiceMember() || authority == system.MedAIAdminAuthority && key.ComputeRole == "admin" {
			var account system.SysUser
			if db.First(&account, id).Error != nil || utils.ReconcileComputeGrant(ctx, &account) != nil ||
				account.UUID == uuid.Nil || account.AuthorityId != authority || account.ComputeRole != key.ComputeRole ||
				account.SessionVersion < key.SessionVersion ||
				(account.ExternalSub == nil && (account.UUID != key.AccountUUID || account.SessionVersion != key.SessionVersion)) {
				return inst, ssh.ErrNoAuth
			}
			grant = fmt.Sprintf("%s/%d", account.UUID, account.SessionVersion)
		} else {
			// A local administrator's key is valid only for its exact session.
			if utils.ValidateComputeSession(ctx, &claims) != nil {
				return inst, ssh.ErrNoAuth
			}
			grant = fmt.Sprintf("%s/%d", key.AccountUUID, key.SessionVersion)
		}
		// The status round trip can overlap a revocation and restoration. Verify
		// the signed registration still exists after reconciling the account.
		registered := db.Model(&instance.SSHKey{}).Select("1").Where("id = ? AND owner_id = ? AND fingerprint = ?", keyID, id, key.Fingerprint)
		query = query.Where("EXISTS (?)", registered)
	default:
		return inst, ssh.ErrNoAuth
	}
	if p.Extensions["binding"] == "" {
		p.Extensions["grant"] = grant
	} else if p.Extensions["grant"] != grant {
		return inst, ssh.ErrNoAuth
	}
	if query.First(&inst, target).Error != nil || instance.EffectiveSSHAuthMode(inst.SshAuthMode) != mode ||
		inst.NodeId == nil || *inst.NodeId <= 0 || inst.ContainerId == nil || *inst.ContainerId == "" {
		return inst, ssh.ErrNoAuth
	}
	if mode != instance.SSHAuthKey && (inst.SshPasswordHash == "" || p.Extensions["passwordVersion"] != fmt.Sprintf("%x", sha256.Sum256([]byte(inst.SshPasswordHash)))) {
		return inst, ssh.ErrNoAuth
	}
	if want := p.Extensions["binding"]; want != "" && binding(inst) != want {
		return inst, ssh.ErrNoAuth
	}
	return inst, nil
}

func inspectRunning(ctx context.Context, inst instance.Instance) (*engine.Client, container.InspectResponse, error) {
	if inst.NodeId == nil || *inst.NodeId <= 0 || inst.ContainerId == nil || *inst.ContainerId == "" {
		return nil, container.InspectResponse{}, ssh.ErrNoAuth
	}
	var node computenode.ComputeNode
	if global.GVA_DB.WithContext(ctx).First(&node, *inst.NodeId).Error != nil {
		return nil, container.InspectResponse{}, ssh.ErrNoAuth
	}
	cli, err := new(instances.DockerService).CreateDockerClient(&node)
	if err != nil {
		return nil, container.InspectResponse{}, err
	}
	info, err := cli.Inspect(ctx, *inst.ContainerId)
	if err != nil || info.ID != *inst.ContainerId || info.State == nil || info.State.Status != "running" || !info.State.Running || info.State.Paused || info.State.Restarting || info.State.Dead {
		cli.Close()
		return nil, container.InspectResponse{}, ssh.ErrNoAuth
	}
	return cli, info, nil
}

func runningClient(ctx context.Context, inst instance.Instance, p *ssh.Permissions) (*engine.Client, error) {
	cli, info, err := inspectRunning(ctx, inst)
	if err != nil {
		return nil, err
	}
	if project := p.Extensions["project"]; project != "" && project != projectUsername(ctx, inst, info, p.Extensions["grant"]) {
		cli.Close()
		return nil, ssh.ErrNoAuth
	}
	// A stop/start between two checks keeps the same Docker ID. Bind the
	// connection to one run, writing permissions only during authentication.
	if info.State.StartedAt == "" || (p.Extensions["binding"] != "" && p.Extensions["startedAt"] != info.State.StartedAt) {
		cli.Close()
		return nil, ssh.ErrNoAuth
	}
	if p.Extensions["binding"] == "" {
		p.Extensions["startedAt"] = info.State.StartedAt
	}
	return cli, nil
}

// AuthorizeSession rechecks the original identity, current grant,
// credential generation, ownership and running target for every SSH channel.
func AuthorizeSession(ctx context.Context, p *ssh.Permissions) (instance.Instance, error) {
	if p == nil || p.Extensions["binding"] == "" {
		return instance.Instance{}, ssh.ErrNoAuth
	}
	inst, err := authorizedInstance(ctx, p)
	if err != nil {
		return instance.Instance{}, err
	}
	cli, err := runningClient(ctx, inst, p)
	if err != nil {
		return instance.Instance{}, err
	}
	cli.Close()
	return inst, nil
}

func recordSSH(p *ssh.Permissions, action, result, reason string) {
	recordSSHTarget(p, action, result, reason, fmt.Sprintf("instance/%d", number(p, targetInstanceIDKey)))
}

func recordSSHTarget(p *ssh.Permissions, action, result, reason, target string) {
	actor, role, _ := GetUserFromPermissions(p)
	id := number(p, targetInstanceIDKey)
	kind := "anonymous"
	if actor != 0 {
		kind = "member"
		if role == system.MedAIAdminAuthority {
			kind = "admin"
		}
	}
	event := system.ComputeEvent{RequestID: uuid.NewString(), ActorID: actor, ActorKind: kind, InstanceID: id,
		Action: action, Result: result, Reason: reason, Target: target}
	if number(p, uploadIDKey) != 0 {
		event.OwnerID = actor
	}
	var inst instance.Instance
	if id != 0 && global.GVA_DB.Select("user_id").First(&inst, id).Error == nil && inst.UserId != nil && *inst.UserId > 0 {
		event.OwnerID = uint(*inst.UserId)
	}
	// Keep the full unsigned ID in the event. Do not wrap the legacy signed field.
	var legacyID int
	if actor <= math.MaxInt {
		legacyID = int(actor)
	}
	if global.GVA_DB.Create(&system.SysOperationRecord{ComputeEvent: event, UserID: legacyID, Method: "SSH", Path: "/ssh"}).Error != nil {
		global.GVA_LOG.Error("SSH 审计写入失败", zap.String("requestId", event.RequestID))
	}
}

// AuthorizeExecution gates interactive shells and file transfers.
func AuthorizeExecution(ctx context.Context, p *ssh.Permissions) (*engine.Client, instance.Instance, string, error) {
	return authorizeExecution(ctx, p, false)
}

// Remote-SSH bootstrap and forwarding always require a verified personal
// identity, including when the client uses the ordinary inst-N username.
func authorizeExecution(ctx context.Context, p *ssh.Permissions, remote bool) (*engine.Client, instance.Instance, string, error) {
	if p == nil || p.Extensions["binding"] == "" {
		return nil, instance.Instance{}, "", ssh.ErrNoAuth
	}
	inst, err := authorizedInstance(ctx, p)
	if err != nil {
		return nil, instance.Instance{}, "", err
	}
	cli, err := runningClient(ctx, inst, p)
	if err != nil {
		return nil, instance.Instance{}, "", err
	}
	personal := remote || p.Extensions["project"] != "" || number(p, "authorityId") == system.MedAIMemberAuthority
	if err = instances.RequireSystemDiskWrite(ctx, inst); err == nil && (personal || instances.NetworkIsolationEnabled()) {
		_, err = instances.CheckNetworkIsolation(ctx, cli, *inst.ContainerId)
	}
	var user string
	if err == nil && personal {
		details, inspectErr := cli.Inspect(ctx, *inst.ContainerId)
		if inspectErr != nil || details.ID == "" || details.State == nil ||
			details.ID != *inst.ContainerId || details.State.StartedAt != p.Extensions["startedAt"] || !details.State.Running {
			err = ssh.ErrNoAuth
		} else {
			user, err = instances.PersonalRuntimeUser(ctx, &inst, details)
		}
	}
	if err != nil {
		cli.Close()
		return nil, instance.Instance{}, "", err
	}
	return cli, inst, user, nil
}

// Login is the last successful SSH handshake, independent of shell activity.
type Login struct {
	ActorID   uint      `json:"actorId"`
	CreatedAt time.Time `json:"time"`
}

// LastSSHLogin returns nil when the instance has never been accessed by SSH.
func LastSSHLogin(ctx context.Context, instanceID uint) (*Login, error) {
	var login Login
	result := global.GVA_DB.WithContext(ctx).Model(&system.SysOperationRecord{}).
		Select("actor_id, created_at").Where("instance_id = ? AND action = ? AND result = ?", instanceID, "ssh.login", "success").
		Order("created_at DESC, id DESC").Limit(1).Find(&login)
	if result.Error != nil || result.RowsAffected == 0 {
		return nil, result.Error
	}
	return &login, nil
}
