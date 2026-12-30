package instance

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"go.uber.org/zap"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
}

type TerminalMessage struct {
	Type string `json:"type"`
	Data string `json:"data"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

// PersonalRuntimeUser matches the registered workspace and its actual owner to the Docker user and bind mount.
func PersonalRuntimeUser(ctx context.Context, inst *model.Instance, details container.InspectResponse) (string, error) {
	scope, err := personalRuntimeWorkspace(ctx, inst, details)
	if err != nil {
		return "", err
	}
	scope.Close()
	return details.Config.User, nil
}

func personalRuntimeWorkspace(ctx context.Context, inst *model.Instance, details container.InspectResponse) (*filemanager.Scope, error) {
	var dir model.WorkDirectory
	owner := uint(value(inst.UserId))
	if value(inst.WorkDirectoryID) == 0 || global.GVA_DB.WithContext(ctx).First(&dir, *inst.WorkDirectoryID).Error != nil ||
		dir.NodeID != uint(value(inst.NodeId)) || dir.RuntimeID == nil || details.Config == nil {
		return nil, errRuntimeIdentity
	}
	scope, err := openAuthorizedWorkDirectory(dir, owner, false)
	if err != nil {
		return nil, errRuntimeIdentity
	}
	user := fmt.Sprintf("%d:%d", *dir.RuntimeID, *dir.RuntimeID)
	if details.Config.User == user {
		for _, m := range details.Mounts {
			if m.Type == "bind" && m.Destination == "/data" && m.Source == dir.Path && m.RW {
				return scope, nil
			}
		}
	}
	scope.Close()
	return nil, errRuntimeIdentity
}

func terminalAuthorized(ctx context.Context, token string, target *model.Instance) bool {
	claims, err := utils.NewJWT().ParseToken(token)
	if err != nil || claims.ExpiresAt == nil || utils.ValidateComputeSession(ctx, claims) != nil {
		return false
	}
	if _, revoked := global.BlackCache.Get(token); revoked {
		return false
	}
	policy := utils.GetCasbin()
	if policy == nil {
		return false
	}
	allowed, err := policy.Enforce(strconv.Itoa(int(claims.AuthorityId)), "/instance/terminal", "GET")
	if err != nil || !allowed {
		return false
	}
	var current model.Instance
	admin := claims.AuthorityId == system.MedAIAdminAuthority
	return (admin || claims.IsSelfServiceMember()) && global.GVA_DB.WithContext(ctx).First(&current, target.ID).Error == nil &&
		current.CanReadContainer(claims.BaseClaims.ID, admin) && value(current.UserId) == value(target.UserId) &&
		value(current.NodeId) == value(target.NodeId) && value(current.ContainerId) == value(target.ContainerId) &&
		value(current.WorkDirectoryID) == value(target.WorkDirectoryID) && current.SshPasswordHash == target.SshPasswordHash &&
		current.SshAuthVersion == target.SshAuthVersion && model.EffectiveSSHAuthMode(current.SshAuthMode) == model.EffectiveSSHAuthMode(target.SshAuthMode) &&
		slices.Equal(current.DatasetMounts, target.DatasetMounts) && slices.Equal(current.ModelMounts, target.ModelMounts)
}

func (s *InstanceService) HandleTerminal(c *gin.Context, inst *model.Instance, shell string) {
	claims := c.MustGet("claims").(*request.CustomClaims)
	token := utils.GetToken(c)
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	node, err := containerNode(ctx, inst)
	if err != nil || value(inst.ContainerId) == "" {
		response.FailWithMessage("实例不可用", c)
		return
	}
	cli, err := dockerService.CreateDockerClient(node)
	if err != nil {
		response.FailWithMessage("无法连接实例节点", c)
		return
	}
	defer cli.Close()
	if claims.IsSelfServiceMember() || NetworkIsolationEnabled() {
		if _, err := CheckNetworkIsolation(ctx, cli, *inst.ContainerId); err != nil {
			response.FailWithMessage("实例网络隔离未就绪，请联系管理员", c)
			return
		}
	}
	details, err := cli.Inspect(ctx, *inst.ContainerId)
	if err != nil || details.ID != *inst.ContainerId || details.State == nil || !details.State.Running || details.State.Status != "running" {
		response.FailWithMessage("请先启动实例", c)
		return
	}
	user := ""
	if claims.IsSelfServiceMember() {
		user, err = PersonalRuntimeUser(ctx, inst, details)
		if err != nil {
			response.FailWithMessage("实例运行身份未核实，请联系管理员", c)
			return
		}
	}
	if !terminalAuthorized(ctx, token, inst) {
		response.NoPermission(c)
		return
	}
	ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		global.GVA_LOG.Debug("WebSocket升级失败", zap.Error(err))
		return
	}
	defer ws.Close()
	ws.SetReadLimit(64 * 1024)

	errorMessage := func(msg string) {
		_ = ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_ = ws.WriteJSON(map[string]string{"type": "error", "message": msg})
	}
	shellCommand := "/bin/bash"
	if shell == "sh" {
		shellCommand = "/bin/sh"
	}
	exec, err := cli.ExecCreate(ctx, *inst.ContainerId, client.ExecCreateOptions{
		User: user, AttachStdin: true, AttachStdout: true, AttachStderr: true, TTY: true,
		Cmd: []string{shellCommand}, Env: []string{"TERM=xterm-256color"},
	})
	if err != nil {
		errorMessage("无法启动终端，请确认容器正在运行")
		return
	}
	attached, err := cli.ExecAttach(ctx, exec.ID, client.ExecAttachOptions{TTY: true})
	if err != nil {
		errorMessage("无法连接容器终端")
		return
	}

	defer openSession(inst.ID, true)()
	if attachedHook, ok := c.Get("terminalAttached"); ok {
		attachedHook.(func())()
	}
	c.Set("terminalReason", "stream_closed")
	var revoked bool
	checked := make(chan struct{})
	go func() {
		defer close(checked)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				valid := terminalAuthorized(ctx, token, inst)
				if !valid && ctx.Err() == nil {
					revoked = true
					cancel()
					_ = ws.Close()
					attached.Close()
					return
				}
			}
		}
	}()
	defer func() {
		cancel()
		<-checked
		if revoked {
			c.Set("terminalReason", "session_revoked")
		}
	}()
	var writeMu sync.Mutex
	write := func(kind int, data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		if err := ws.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return err
		}
		return ws.WriteMessage(kind, data)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer ws.Close()
		buf := make([]byte, 32*1024)
		for {
			n, err := attached.Reader.Read(buf)
			if n > 0 && write(websocket.BinaryMessage, buf[:n]) != nil {
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() {
		attached.Close()
		_ = ws.Close()
		<-done
	}()

	for {
		kind, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		if kind != websocket.TextMessage {
			continue
		}
		var msg TerminalMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			msg.Type = "input"
			msg.Data = string(data)
		}
		switch msg.Type {
		case "input":
			if _, err := attached.Conn.Write([]byte(msg.Data)); err != nil {
				c.Set("terminalReason", "stream_error")
				return
			}
		case "resize":
			if msg.Cols > 0 && msg.Cols <= 1000 && msg.Rows > 0 && msg.Rows <= 1000 {
				_, _ = cli.ExecResize(ctx, exec.ID, client.ExecResizeOptions{
					Height: uint(msg.Rows), Width: uint(msg.Cols),
				})
			}
		case "ping":
			if err := write(websocket.TextMessage, []byte(`{"type":"pong"}`)); err != nil {
				return
			}
		}
	}
}
