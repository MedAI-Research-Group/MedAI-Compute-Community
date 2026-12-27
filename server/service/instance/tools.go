package instance

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/toolproxy"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"golang.org/x/net/publicsuffix"
)

var toolsGateway *toolproxy.Gateway
var toolPool toolproxy.Pool
var errTool = errors.New("请核对本人运行中的实例、网络隔离与 /data 下的真实目录")

// StartTools deliberately has no fallback route on the control plane.
func StartTools() error {
	domain, console := os.Getenv("MEDAI_TOOLS_DOMAIN"), os.Getenv("MEDAI_COMPUTE_ORIGIN")
	if domain == "" {
		return nil
	}
	gateway, err := configuredGateway(domain, console, utils.RequireHTTPS(), os.Getenv("MEDAI_TOOLS_ALLOW_HTTP") == "1")
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:18767")
	if err != nil {
		return err
	}
	toolsGateway = gateway
	server := http.Server{Handler: toolsGateway, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute}
	go func() {
		if server.Serve(listener) != nil {
			global.GVA_LOG.Error("工具入口已停止")
		}
	}()
	return nil
}

func configuredGateway(domain, console string, httpsOnly, allowHTTP bool) (*toolproxy.Gateway, error) {
	dns := regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	zone, b := publicsuffix.EffectiveTLDPlusOne(domain)
	if !dns.MatchString(domain) || net.ParseIP(domain) != nil || b != nil || len(domain) > 204 {
		return nil, errors.New("请配置独立的工具域名")
	}
	// Only a literal IPv4 control plane can opt into HTTP. Its cookies
	// cannot be scoped to a parent domain shared with a tool origin.
	if addr, ok := strings.CutPrefix(console, "http://"); ok && allowHTTP && !httpsOnly {
		if ip := net.ParseIP(addr); ip != nil && ip.To4() != nil && ip.String() == addr {
			return toolproxy.NewHTTP(domain, console), nil
		}
	}
	host, ok := strings.CutPrefix(console, "https://")
	site, a := publicsuffix.EffectiveTLDPlusOne(host)
	if !ok || !dns.MatchString(host) || a != nil || site == zone || !httpsOnly {
		return nil, errors.New("请核对控制台协议和独立工具域名")
	}
	return toolproxy.New(domain, console), nil
}

// The supervisor writes metrics outside project subdirectories. Only the
// current run may use its reserved event tree, even for a project at /data.
func tensorBoardDirectory(project, run, dir string) bool {
	if run == "" || dir == "/data" || !strings.HasPrefix(dir, "/data/") || path.Clean(dir) != dir {
		return false
	}
	root, _, _ := strings.Cut(strings.TrimPrefix(dir, "/data/"), "/")
	if strings.HasPrefix(root, "medai-") && strings.HasSuffix(root, ".events") {
		return dir == "/data/medai-"+run+".events"
	}
	return project != "" && (dir == project || strings.HasPrefix(dir, project+"/"))
}

func toolTarget(ctx context.Context, owner, id uint, kind, dir, run string, stop bool) (toolproxy.Target, *engine.Client, error) {
	var target toolproxy.Target
	var inst model.Instance
	var workspace model.WorkDirectory
	db := global.GVA_DB.WithContext(ctx)
	if owner == 0 || id == 0 || len(dir) > 1024 || path.Clean(dir) != dir || strings.ContainsAny(dir, "\\\x00\r\n") || dir != "/data" && !strings.HasPrefix(dir, "/data/") ||
		db.Where("user_id = ?", owner).First(&inst, id).Error != nil || value(inst.ContainerStatus) != "running" || value(inst.WorkDirectoryID) == 0 ||
		db.First(&workspace, *inst.WorkDirectoryID).Error != nil || workspace.IdleSince != nil {
		return target, nil, errTool
	}
	if kind == "tensorboard" {
		var account system.SysUser
		var record model.TrainingRun
		if db.First(&account, owner).Error != nil || !account.ComputeAccessEnabled() || account.ComputeRole != "member" ||
			ownedExperiments(db, account).Where("run = ? AND instance_id = ? AND directory_id = ? AND node_id = ?", run, id, workspace.ID, workspace.NodeID).First(&record).Error != nil ||
			record.Run != run || (!stop && !tensorBoardDirectory(record.Project, record.Run, dir)) {
			return target, nil, errors.New("请在本人的原实例中选择该批次项目下独立的事件子目录")
		}
	}
	scope, err := openAuthorizedWorkDirectory(workspace, owner, false)
	if err != nil {
		return target, nil, errTool
	}
	defer scope.Close()
	var inode uint64
	if dir != "/data" {
		entry, err := scope.Stat(strings.TrimPrefix(dir, "/data/"))
		if err != nil || !entry.IsDir() {
			if kind == "tensorboard" {
				return target, nil, errors.New("没有找到事件目录。请将指标写入 MEDAI_EVENT_DIR，或在实验档案中选择该批次的事件目录")
			}
			return target, nil, errTool
		}
		if kind == "tensorboard" {
			st, ok := entry.Sys().(*syscall.Stat_t)
			if !ok {
				return target, nil, errTool
			}
			inode = st.Ino
		}
	}
	node, err := containerNode(ctx, &inst)
	if err != nil {
		return target, nil, errTool
	}
	cli, err := dockerService.CreateDockerClient(node)
	if err != nil {
		return target, nil, errTool
	}
	cid := value(inst.ContainerId)
	info, err := cli.Inspect(ctx, cid)
	if err != nil || !runningTrainingContainer(info, cid) {
		cli.Close()
		return target, nil, errTool
	}
	if kind == "tensorboard" {
		for _, mount := range info.Mounts {
			if strings.HasPrefix(mount.Destination, "/data/") && (dir == mount.Destination || strings.HasPrefix(dir, mount.Destination+"/")) {
				cli.Close()
				return target, nil, errTool
			}
		}
	}
	user, err := PersonalRuntimeUser(ctx, &inst, info)
	if err != nil || user == "" || strings.HasPrefix(user, "0:") {
		cli.Close()
		return target, nil, errTool
	}
	if _, err := CheckNetworkIsolation(ctx, cli, cid); err != nil {
		cli.Close()
		return target, nil, errTool
	}
	target = toolproxy.Target{Run: run, Inode: inode, Kind: kind, Owner: owner, Instance: id, Workspace: workspace.ID, Mount: workspace.Path, Directory: dir, User: user, Container: cid, Boot: info.State.StartedAt}
	return target, cli, nil
}

func toolAuthorized(ctx context.Context, token string, t toolproxy.Target, route string) bool {
	claims, err := utils.NewJWT().ParseToken(token)
	if err != nil || !claims.IsSelfServiceMember() || claims.BaseClaims.ID != t.Owner || claims.ExpiresAt == nil || utils.ValidateComputeSession(ctx, claims) != nil {
		return false
	}
	if _, revoked := global.BlackCache.Get(token); revoked {
		return false
	}
	policy := utils.GetCasbin()
	if policy == nil {
		return false
	}
	allowed, err := policy.Enforce(strconv.Itoa(int(claims.AuthorityId)), route, "POST")
	if err != nil || !allowed {
		return false
	}
	current, cli, err := toolTarget(ctx, t.Owner, t.Instance, t.Kind, t.Directory, t.Run, false)
	if err != nil {
		return false
	}
	cli.Close()
	return current == t
}

func OpenTool(ctx context.Context, token string, owner, id uint, dir, op, run string) (toolproxy.Link, error) {
	var empty toolproxy.Link
	if op != "open" && op != "stop" {
		return empty, errTool
	}
	if toolsGateway == nil {
		return empty, errors.New("管理员尚未配置独立的工具入口")
	}
	ctx, cancel := context.WithTimeout(ctx, 38*time.Second)
	defer cancel()
	kind := "jupyter"
	if run != "" {
		kind = "tensorboard"
	}
	if run == "latest" && op == "open" && dir == "" {
		var err error
		run, dir, err = latestToolRun(ctx, owner, id)
		if err != nil {
			return empty, err
		}
	}
	if kind == "tensorboard" && op == "stop" {
		// Authorize by archive and live instance even if the event folder was removed.
		dir = "/data"
	}
	target, cli, err := toolTarget(ctx, owner, id, kind, dir, run, op == "stop")
	if err != nil {
		return empty, err
	}
	// The launch client also owns the exec stream and every relay dial.
	retained := false
	defer func() {
		if !retained {
			cli.Close()
		}
	}()
	if op == "stop" {
		return empty, toolPool.Stop(ctx, target)
	}
	service, err := toolPool.Open(ctx, target, func(ctx context.Context) (*toolproxy.Service, error) {
		s, err := launchTool(ctx, cli, target)
		if err == nil {
			retained = true
			go func() { <-s.Done; cli.Close() }()
		}
		return s, err
	})
	if err != nil {
		return empty, err
	}
	valid := func(ctx context.Context) bool {
		select {
		case <-service.Done:
			return false
		default:
		}
		return toolAuthorized(ctx, token, target, "/instance/"+kind)
	}
	if !valid(ctx) {
		return empty, errTool
	}
	link := toolsGateway.IssueUntil(valid, service, service.Done)
	return link, nil
}

func latestToolRun(ctx context.Context, owner, id uint) (string, string, error) {
	db := global.GVA_DB.WithContext(ctx)
	var account system.SysUser
	var inst model.Instance
	if owner == 0 || id == 0 || db.First(&account, owner).Error != nil || !account.ComputeAccessEnabled() || account.ComputeRole != "member" ||
		db.Where("user_id = ?", owner).First(&inst, id).Error != nil || value(inst.WorkDirectoryID) == 0 {
		return "", "", errTool
	}
	var record model.TrainingRun
	if ownedExperiments(db, account).Where("instance_id = ? AND directory_id = ? AND node_id = ?", id, *inst.WorkDirectoryID, value(inst.NodeId)).
		Order("id DESC").First(&record).Error != nil || record.Run == "" {
		return "", "", errors.New("该实例还没有训练批次。请先提交训练并将指标写入 MEDAI_EVENT_DIR")
	}
	dir := "/data/medai-" + record.Run + ".events"
	return record.Run, dir, nil
}
