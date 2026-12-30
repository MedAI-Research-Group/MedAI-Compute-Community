package jumpbox

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/service/devcomponents"
	instances "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/moby/moby/api/types/container"
	"golang.org/x/crypto/ssh"
)

type RemoteSSHConfig struct {
	ComponentCache bool   `json:"componentCache"`
	SSHAuthMode    string `json:"sshAuthMode"`
	OwnerID        uint   `json:"ownerId"`
	InstanceID     uint   `json:"instanceId"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Fingerprint    string `json:"fingerprint"`
	Username       string `json:"username,omitempty"`
	Ready          bool   `json:"ready"`
	Reason         string `json:"reason,omitempty"`
}

// This public routing label confers no access. Recompute it on the signed
// handshake, each channel and the gateway's periodic session check.
func projectUsername(ctx context.Context, inst instance.Instance, info container.InspectResponse, grant string) string {
	if grant == "" || info.State.StartedAt == "" || inst.WorkDirectoryID == nil {
		return ""
	}
	user, err := instances.PersonalRuntimeUser(ctx, &inst, info)
	if err != nil || user == "" {
		return ""
	}
	identity := fmt.Sprintf("%d/%s/%d/%d/%s/%s/%d/%s", *inst.UserId, grant, inst.ID, *inst.NodeId,
		info.ID, info.State.StartedAt, *inst.WorkDirectoryID, user)
	sum := sha256.Sum256([]byte(identity))
	return fmt.Sprintf("inst-%d-%x", inst.ID, sum[:16])
}

// RemoteSSHProject uses only the authenticated owner and the fixed /data mount.
// The browser cannot select a gateway, OS user, working path or container.
func RemoteSSHProject(ctx context.Context, claims *request.CustomClaims, id uint) (RemoteSSHConfig, error) {
	var out RemoteSSHConfig
	var inst instance.Instance
	db := global.GVA_DB.WithContext(ctx)
	if !claims.CanManageSSH() || id == 0 ||
		db.Where("user_id = ?", claims.BaseClaims.ID).First(&inst, id).Error != nil {
		return out, ssh.ErrNoAuth
	}
	gateway := Status()
	out = RemoteSSHConfig{ComponentCache: devcomponents.Default.Enabled(), SSHAuthMode: instance.EffectiveSSHAuthMode(inst.SshAuthMode), OwnerID: claims.BaseClaims.ID, InstanceID: id, Host: gateway.Host,
		Port: gateway.Port, Fingerprint: gateway.Fingerprint}
	if !gateway.Enabled || !gateway.Running || gateway.Fingerprint == "" {
		out.Reason = "SSH 网关不可用，请联系管理员。"
		return out, nil
	}
	cli, info, err := inspectRunning(ctx, inst)
	if err != nil {
		out.Reason = "请先启动实例，若已运行请联系管理员核对节点。"
		return out, nil
	}
	defer cli.Close()
	grant := fmt.Sprintf("%s/%d", claims.UUID, claims.SessionVersion)
	out.Username = projectUsername(ctx, inst, info, grant)
	if out.Username == "" {
		out.Reason = "无法确认 /data 工作目录或运行身份，请联系管理员核对挂载。"
		return out, nil
	}
	var keys int64
	if out.SSHAuthMode != instance.SSHAuthPassword && (db.Model(&instance.SSHKey{}).Where("owner_id = ? AND authority_id = ? AND compute_role = ? AND session_version <= ?",
		out.OwnerID, claims.AuthorityId, claims.ComputeRole, claims.SessionVersion).Count(&keys).Error != nil || keys == 0) {
		out.Reason = "请先登记个人 SSH 公钥，再重新打开。"
	} else if out.SSHAuthMode != instance.SSHAuthKey && inst.SshPasswordHash == "" {
		out.Reason = "请先设置实例密码，再重新打开。"
	} else if instances.RequireSystemDiskWrite(ctx, inst) != nil {
		out.Reason = "请核对系统盘及工作目录额度，或联系管理员。"
	} else if _, err := instances.CheckNetworkIsolation(ctx, cli, *inst.ContainerId); err != nil {
		out.Reason = "实例网络隔离未就绪，请联系管理员。"
	} else {
		out.Ready = true
	}
	return out, nil
}
