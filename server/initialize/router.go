package initialize

import (
	"net/http"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/middleware"
	portRouter "github.com/flipped-aurora/gin-vue-admin/server/plugin/portforward/router"
	"github.com/flipped-aurora/gin-vue-admin/server/router"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpuguard"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func Routers() *gin.Engine {
	engine := gin.New()
	engine.Use(gin.Recovery())
	if err := engine.SetTrustedProxies([]string{"127.0.0.1"}); err != nil {
		panic(err)
	}

	public := engine.Group(global.GVA_CONFIG.System.RouterPrefix)
	public.GET("/health", func(c *gin.Context) {
		if c.Request.Host == "127.0.0.1:18880" && c.RemoteIP() == "127.0.0.1" && gpuguard.Idle(global.GVA_DB, c.GetHeader("X-MedAI-Probe")) {
			c.Header("X-MedAI-Idle", "yes")
		}
		c.JSON(http.StatusOK, "ok")
	})
	for _, path := range []string{"/init/*path", "/autoCode/*path"} {
		public.Any(path, func(c *gin.Context) { c.AbortWithStatus(http.StatusForbidden) })
	}

	system := router.RouterGroupApp.System
	system.InitBaseRouter(public)

	authenticated := engine.Group(global.GVA_CONFIG.System.RouterPrefix, middleware.RequireWebHTTPS, middleware.ComputeAudit, middleware.JWTAuth())
	authenticated.Use(func(c *gin.Context) {
		user := utils.GetUserInfo(c)
		if user == nil || user.BaseClaims.ID == 0 {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		defer gpuguard.Enter(user.BaseClaims.ID, user.NickName, c.Request.Method, strings.TrimPrefix(c.FullPath(), global.GVA_CONFIG.System.RouterPrefix))()
		if id := gpuguard.Reminder(user.BaseClaims.ID); id != "" {
			c.Header("X-MedAI-Maintenance", id)
		}
		if c.Request.Method != http.MethodGet {
			if guard := gpuguard.Read(false); guard != nil && guard.State == "maintenance" {
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": 7, "msg": "服务器正在维护，请稍后再试"})
				return
			}
		}
		c.Next()
	})
	private := authenticated.Group("", middleware.CasbinHandler())
	system.InitApiRouter(private, private)
	system.InitJwtRouter(private)
	system.InitUserRouter(private)
	system.InitMenuRouter(private)
	system.InitSystemRouter(private)
	system.InitHostSystemRouter(private)
	system.InitDatasetsRouter(authenticated)
	router.RouterGroupApp.Instance.InitModelLibrary(authenticated)
	router.RouterGroupApp.Instance.InitDatasetLibrary(authenticated)
	system.InitCasbinRouter(private)
	system.InitAuthorityRouter(private)
	system.InitAuthorityBtnRouterRouter(private)

	initBizRouter(private, private)
	portRouter.PortForward.Init(private, private)
	global.GVA_ROUTERS = engine.Routes()
	return engine
}
