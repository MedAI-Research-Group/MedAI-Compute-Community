package jumpbox

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/service/devcomponents"
	instances "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
)

// JumpboxService SSH跳板机服务
type JumpboxService struct {
	config      *ssh.ServerConfig
	fingerprint string
	active      atomic.Int64
	running     atomic.Bool
}

var jumpboxService *JumpboxService

type Overview struct {
	Host              string `json:"host"`
	Port              int    `json:"port"`
	Enabled           bool   `json:"enabled"`
	Running           bool   `json:"running"`
	Fingerprint       string `json:"fingerprint"`
	ActiveConnections int64  `json:"activeConnections"`
}

func Address() (host string, port int) {
	host, port = global.GVA_CONFIG.Jumpbox.ServerIp, global.GVA_CONFIG.Jumpbox.Port
	if host == "" {
		host = "localhost"
	}
	if port == 0 {
		port = 2026
	}
	return
}

func DirectCommand(id uint) (string, string) {
	host, port := Address()
	username := fmt.Sprintf("inst-%d", id)
	return username, fmt.Sprintf("ssh -p %d %s@%s", port, username, host)
}

func Status() Overview {
	host, port := Address()
	result := Overview{Host: host, Port: port, Enabled: global.GVA_CONFIG.Jumpbox.Enabled}
	if service := jumpboxService; service != nil {
		result.Running = service.running.Load()
		result.Fingerprint = service.fingerprint
		result.ActiveConnections = service.active.Load()
	}
	return result
}

// StartJumpboxServer 启动SSH跳板机服务器
func StartJumpboxServer() error {
	if !global.GVA_CONFIG.Jumpbox.Enabled {
		global.GVA_LOG.Info("SSH跳板机未启用")
		return nil
	}

	_, port := Address()

	if err := devcomponents.Default.Start(os.Getenv("MEDAI_VSCODE_CACHE_DIR")); err != nil {
		global.GVA_LOG.Warn("开发环境组件缓存不可用，继续使用客户端安装")
	} else if id := os.Getenv("MEDAI_VSCODE_WARM_COMMIT"); id != "" {
		if err := devcomponents.Default.Warm(id); err != nil {
			global.GVA_LOG.Warn("开发环境组件预缓存未启动")
		}
	}
	// 生成或加载主机密钥
	signer, err := getHostKey()
	if err != nil {
		return fmt.Errorf("获取主机密钥失败: %v", err)
	}

	// 配置SSH服务器
	config := serverConfig(signer)

	listener, err := net.Listen("tcp", net.JoinHostPort(global.GVA_CONFIG.Jumpbox.ServerIp, fmt.Sprint(port)))
	if err != nil {
		return fmt.Errorf("bind SSH jumpbox: %w", err)
	}
	jumpboxService = &JumpboxService{config: config, fingerprint: ssh.FingerprintSHA256(signer.PublicKey())}
	jumpboxService.running.Store(true)
	go jumpboxService.listen(listener)

	global.GVA_LOG.Info("SSH跳板机服务器已启动", zap.Int("port", port))
	return nil
}

// listen 监听连接
func (s *JumpboxService) listen(listener net.Listener) {
	defer listener.Close()
	defer s.running.Store(false)

	global.GVA_LOG.Info("SSH跳板机正在监听", zap.String("address", listener.Addr().String()))

	for {
		conn, err := listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			global.GVA_LOG.Error("接受SSH连接失败", zap.Error(err))
			continue
		}

		// 为每个连接启动goroutine
		go s.handleConnection(conn)
	}
}

// handleConnection 处理SSH连接
func (s *JumpboxService) handleConnection(conn net.Conn) {
	defer conn.Close()

	// 升级为SSH连接
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	// An unsigned key offer cannot identify an actor. Record at most one
	// anonymous denial per failed handshake, never the proposed username.
	config := *s.config
	var attempted, attemptedUpload uint
	var audited bool
	config.AuthLogCallback = func(meta ssh.ConnMetadata, method string, err error) {
		attempted = targetID(meta.User())
		attemptedUpload = uploadID(meta.User())
		if method == "password" {
			audited = true
		}
	}
	sshConn, chans, reqs, err := ssh.NewServerConn(conn, &config)
	_ = conn.SetDeadline(time.Time{})
	if err != nil {
		if !audited && attemptedUpload != 0 {
			recordUpload(uploadPermissions(attemptedUpload), "login", "denied", "invalid_credentials_or_access")
		}
		if !audited && attempted != 0 {
			recordSSH(&ssh.Permissions{Extensions: map[string]string{targetInstanceIDKey: fmt.Sprint(attempted)}}, "ssh.login", "denied", "invalid_credentials_or_access")
		}
		global.GVA_LOG.Warn("SSH握手失败", zap.String("remote", conn.RemoteAddr().String()))
		return
	}
	defer sshConn.Close()
	s.active.Add(1)
	defer s.active.Add(-1)
	if id := uploadID(sshConn.User()); id != 0 {
		if id == number(sshConn.Permissions, uploadIDKey) {
			handleUpload(conn, sshConn.Permissions, chans, reqs)
		}
		return
	}
	instances.MarkSSHLogin(number(sshConn.Permissions, targetInstanceIDKey))
	recordSSH(sshConn.Permissions, "ssh.login", "success", "")
	ctx, cancel := context.WithCancel(context.Background())
	recheckDone := make(chan struct{})
	defer func() { <-recheckDone }()
	defer cancel()
	go func() {
		defer close(recheckDone)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				check, cancelCheck := context.WithTimeout(ctx, 8*time.Second)
				_, err := AuthorizeSession(check, sshConn.Permissions)
				cancelCheck()
				if err != nil && ctx.Err() == nil {
					_ = sshConn.Close()
					recordSSH(sshConn.Permissions, "ssh.disconnect", "denied", "access_changed")
					return
				}
			}
		}
	}()

	// 处理全局请求
	go func() {
		for req := range reqs {
			switch req.Type {
			case "keepalive@openssh.com":
				req.Reply(true, nil)
			default:
				req.Reply(false, nil)
			}
		}
	}()

	// 处理通道请求
	for newChannel := range chans {
		if newChannel.ChannelType() == "direct-tcpip" {
			go forwardInstancePort(ctx, newChannel, sshConn.Permissions)
			continue
		}
		go HandleSession(newChannel, sshConn.Permissions)
	}

	// 连接会保持打开直到客户端断开
	// chans通道关闭时，循环退出，函数返回，连接关闭
}

// getHostKey 获取或生成主机密钥
func getHostKey() (ssh.Signer, error) {
	// 如果配置了密钥路径，尝试加载
	if global.GVA_CONFIG.Jumpbox.HostKey != "" {
		keyPath := global.GVA_CONFIG.Jumpbox.HostKey
		if _, err := os.Stat(keyPath); err == nil {
			privateBytes, err := os.ReadFile(keyPath)
			if err != nil {
				return nil, fmt.Errorf("读取密钥文件失败: %v", err)
			}

			signer, err := ssh.ParsePrivateKey(privateBytes)
			if err != nil {
				return nil, fmt.Errorf("解析密钥失败: %v", err)
			}

			global.GVA_LOG.Info("已加载SSH主机密钥", zap.String("path", keyPath))
			return signer, nil
		}
	}

	// 生成新的密钥
	global.GVA_LOG.Info("生成新的SSH主机密钥")
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("生成RSA密钥失败: %v", err)
	}

	// 如果配置了密钥路径，保存密钥
	if global.GVA_CONFIG.Jumpbox.HostKey != "" {
		keyPath := global.GVA_CONFIG.Jumpbox.HostKey
		keyDir := filepath.Dir(keyPath)
		if err := os.MkdirAll(keyDir, 0700); err != nil {
			global.GVA_LOG.Warn("创建密钥目录失败", zap.Error(err))
		} else {
			// 保存私钥
			privateKeyPEM := &pem.Block{
				Type:  "RSA PRIVATE KEY",
				Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
			}
			privateKeyBytes := pem.EncodeToMemory(privateKeyPEM)
			if err := os.WriteFile(keyPath, privateKeyBytes, 0600); err != nil {
				global.GVA_LOG.Warn("保存密钥文件失败", zap.Error(err))
			} else {
				global.GVA_LOG.Info("已保存SSH主机密钥", zap.String("path", keyPath))
			}
		}
	}

	// 转换为SSH签名器
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		return nil, fmt.Errorf("创建签名器失败: %v", err)
	}

	return signer, nil
}

// getBanner 获取SSH欢迎信息
func getBanner() string {
	banner := global.GVA_CONFIG.Jumpbox.Banner
	if banner == "" {
		banner = "欢迎使用SSH跳板机服务\r\n"
	}
	return banner
}
