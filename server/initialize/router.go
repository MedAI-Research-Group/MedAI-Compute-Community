package initialize

import (
	"net/http"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/middleware"
	portRouter "github.com/flipped-aurora/gin-vue-admin/server/plugin/portforward/router"
	"github.com/flipped-aurora/gin-vue-admin/server/router"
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
		c.JSON(http.StatusOK, "ok")
	})
	for _, path := range []string{"/init/*path", "/autoCode/*path"} {
		public.Any(path, func(c *gin.Context) { c.AbortWithStatus(http.StatusForbidden) })
	}

	system := router.RouterGroupApp.System
	system.InitBaseRouter(public)

	authenticated := engine.Group(global.GVA_CONFIG.System.RouterPrefix, middleware.RequireWebHTTPS, middleware.ComputeAudit, middleware.JWTAuth())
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
