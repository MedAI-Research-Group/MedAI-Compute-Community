package system

import (
	"github.com/flipped-aurora/gin-vue-admin/server/middleware"
	"github.com/gin-gonic/gin"
)

type BaseRouter struct{}

func (s *BaseRouter) InitBaseRouter(Router *gin.RouterGroup) (R gin.IRoutes) {
	baseRouter := Router.Group("base")
	{
		baseRouter.POST("login", middleware.RequireWebHTTPS, baseApi.Login)
		baseRouter.POST("captcha", baseApi.Captcha)
		baseRouter.POST("sso/exchange", middleware.RequireWebHTTPS, baseApi.ExchangeWithPasswordSetup)
		baseRouter.POST("sso/sync-user", baseApi.SyncMedAIPulseUser)
		baseRouter.POST("sso/weekly-summary", baseApi.WeeklySummary)
		baseRouter.POST("sso/output-experiments", baseApi.OutputExperiments)
	}
	return baseRouter
}
