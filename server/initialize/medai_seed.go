package initialize

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	gormadapter "github.com/casbin/gorm-adapter/v3"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	"github.com/flipped-aurora/gin-vue-admin/server/model/product"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const adminRole = system.MedAIAdminAuthority
const memberRole = system.MedAILegacyAuthority

var apiGroups = map[string]string{
	"api": "接口管理", "authority": "角色管理", "authorityBtn": "按钮权限", "casbin": "接口权限",
	"computeNode": "算力节点", "imageRegistry": "镜像库", "instance": "实例管理",
	"jwt": "会话", "menu": "菜单", "portForward": "端口转发", "productSpec": "产品规格",
	"system": "系统", "hostSystem": "宿主机运维", "datasets": "数据集", "user": "用户",
	"workDirectories": "工作目录",
}

func SeedMedAI(path string, routes gin.RoutesInfo) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var passwords map[string]string
	if err := json.Unmarshal(content, &passwords); err != nil {
		return err
	}

	administrator := system.SysAuthority{AuthorityId: adminRole, AuthorityName: "管理员", ParentId: ptr(uint(0)), DefaultRouter: "dashboard"}
	member := system.SysAuthority{AuthorityId: memberRole, AuthorityName: "只读成员", ParentId: ptr(uint(0)), DefaultRouter: "dashboard"}
	users := []system.SysUser{
		{UUID: uuid.New(), Username: "admin", NickName: "管理员", AuthorityId: adminRole, Authorities: []system.SysAuthority{administrator}},
		{UUID: uuid.New(), Username: "member1", NickName: "成员", AuthorityId: memberRole, Authorities: []system.SysAuthority{member}},
	}
	for i := range users {
		password := passwords[users[i].Username]
		if len(password) != 24 {
			return fmt.Errorf("invalid bootstrap password length for %s", users[i].Username)
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		users[i].Password = string(hash)
	}

	node, err := localComputeNode()
	if err != nil {
		return err
	}
	if utils.GetCasbin() == nil {
		return fmt.Errorf("cannot initialize Casbin")
	}
	return global.GVA_DB.Transaction(func(tx *gorm.DB) error {
		var usersCount int64
		if err := tx.Unscoped().Model(&system.SysUser{}).Count(&usersCount).Error; err != nil {
			return err
		}
		if usersCount != 0 {
			return fmt.Errorf("MedAI bootstrap requires an empty users table")
		}
		if err := tx.Create(&[]system.SysAuthority{administrator, member}).Error; err != nil {
			return err
		}
		if err := tx.Create(&users).Error; err != nil {
			return err
		}
		if err := seedMenus(tx, &administrator, &member); err != nil {
			return err
		}
		if err := seedAPIs(tx, routes); err != nil {
			return err
		}
		if err := reconcileMedAIReadOnlyRoles(tx); err != nil {
			return err
		}
		if err := tx.Create(&node).Error; err != nil {
			return err
		}
		for _, tag := range []string{"medai/ubuntu:24.04", "medai/python:3.12-slim"} {
			image := imageregistry.ImageRegistry{
				Name: &tag, Address: &tag, Source: ptr("本地 Docker"), IsOnShelf: ptr(true), SupportMemorySplit: ptr(false),
			}
			if err := tx.Create(&image).Error; err != nil {
				return err
			}
		}
		specs := []product.ProductSpec{
			cpuSpec("基础开发型", 4, 8),
			cpuSpec("标准科研型", 8, 32),
			cpuSpec("高配计算型", 16, 64),
		}
		return tx.Create(&specs).Error
	})
}

func seedMenus(tx *gorm.DB, administrator, member *system.SysAuthority) error {
	menu := func(name, title, icon, component string, order int) system.SysBaseMenu {
		return system.SysBaseMenu{
			Name: name, Path: name, Component: component, Sort: order,
			Meta: system.Meta{Title: title, Icon: icon},
		}
	}
	rows := []system.SysBaseMenu{
		menu("dashboard", "仪表盘", "Odometer", "view/dashboard/index.vue", 1),
		menu("instance", "实例管理", "Box", "view/instance/instance/instance.vue", 2),
		menu("portForward", "端口转发", "Connection", "plugin/portforward/view/portForward.vue", 3),
		menu("computeNode", "算力节点", "Cpu", "view/computenode/computeNode/computeNode.vue", 4),
		menu("productSpec", "产品规格", "Grid", "view/product/productSpec/productSpec.vue", 5),
		menu("imageRegistry", "镜像库", "Files", "view/imageregistry/imageRegistry/imageRegistry.vue", 6),
		menu("usersAccess", "用户与权限", "User", "view/superAdmin/usersAccess.vue", 7),
		menu("person", "个人信息", "User", "view/person/person.vue", 8),
	}
	if err := tx.Create(&rows).Error; err != nil {
		return err
	}
	if err := tx.Model(administrator).Association("SysBaseMenus").Append(rows[:7]); err != nil {
		return err
	}
	memberMenus := []system.SysBaseMenu{rows[0], rows[1]}
	return tx.Model(member).Association("SysBaseMenus").Append(&memberMenus)
}

const resetInstancePasswordPath = "/instance/resetPassword"

func resetInstancePasswordAPI() system.SysApi {
	return system.SysApi{Path: resetInstancePasswordPath, Method: "POST", ApiGroup: apiGroups["instance"], Description: "设置或重置容器 SSH 密码"}
}

func seedAPIs(tx *gorm.DB, routes gin.RoutesInfo) error {
	var apis []system.SysApi
	var rules []gormadapter.CasbinRule
	for _, route := range routes {
		path := strings.TrimPrefix(route.Path, global.GVA_CONFIG.System.RouterPrefix)
		parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
		group, ok := apiGroups[parts[0]]
		if !ok {
			continue
		}
		api := system.SysApi{
			Path: path, Method: route.Method, ApiGroup: group, Description: parts[len(parts)-1],
		}
		if path == resetInstancePasswordPath && route.Method == "POST" {
			api = resetInstancePasswordAPI()
		}
		apis = append(apis, api)
		rules = append(rules, gormadapter.CasbinRule{Ptype: "p", V0: strconv.Itoa(adminRole), V1: path, V2: route.Method})
	}
	if err := tx.Create(&apis).Error; err != nil {
		return err
	}
	return tx.Create(&rules).Error
}

func localComputeNode() (computenode.ComputeNode, error) {
	var root, data syscall.Statfs_t
	if err := syscall.Statfs("/", &root); err != nil {
		return computenode.ComputeNode{}, err
	}
	if err := syscall.Statfs("/data", &data); err != nil {
		return computenode.ComputeNode{}, err
	}
	var memory syscall.Sysinfo_t
	if err := syscall.Sysinfo(&memory); err != nil {
		return computenode.ComputeNode{}, err
	}
	const gib = 1 << 30
	ip := global.GVA_CONFIG.Jumpbox.ServerIp
	return computenode.ComputeNode{
		Name: ptr("medai"), Region: ptr("本地"), Cpu: ptr(int64(runtime.NumCPU())),
		Memory:     ptr(int64(uint64(memory.Totalram) * uint64(memory.Unit) / gib)),
		SystemDisk: ptr(int64(root.Blocks * uint64(root.Bsize) / gib)),
		DataDisk:   ptr(int64(data.Blocks * uint64(data.Bsize) / gib)),
		PublicIp:   &ip, PrivateIp: &ip, SshPort: ptr(int64(global.GVA_CONFIG.Jumpbox.Port)),
		GpuName: ptr("CPU"), GpuCount: ptr(int64(0)), MemoryCapacity: ptr(int64(0)),
		DockerAddress: ptr("unix:///var/run/docker.sock"), UseTls: ptr(false),
		IsOnShelf: ptr(true), DockerStatus: ptr("unknown"), Remark: ptr("本地 Docker · CPU"),
	}, nil
}

func cpuSpec(name string, cores, memory int64) product.ProductSpec {
	return product.ProductSpec{
		Name:     ptr(fmt.Sprintf("%s (%d核 / %dGB 内存)", name, cores, memory)),
		GpuModel: ptr("CPU"), GpuCount: ptr(int64(0)), MemoryCapacity: ptr(int64(0)),
		CpuCores: &cores, MemoryGb: &memory, SystemDiskGb: ptr(int64(0)), DataDiskGb: ptr(int64(0)),
		PricePerHour: ptr(0.0), IsOnShelf: ptr(true), SupportMemorySplit: ptr(false),
	}
}

func ptr[T any](value T) *T {
	return &value
}
