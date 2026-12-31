package instance

import "github.com/gin-gonic/gin"

func (*InstanceRouter) InitModelLibrary(router *gin.RouterGroup) {
	models := router.Group("models")
	models.GET("", instanceApi.Models)
	models.PUT("", instanceApi.UpdateModel)
	models.GET("quota", instanceApi.ModelQuota)
	models.DELETE("", instanceApi.DeleteModel)
	models.POST("reviews", instanceApi.ApplyForPublication)
	models.GET("reviews", instanceApi.ModelReviews)
	models.GET("reviews/file", instanceApi.ModelReviewFile)
	models.POST("reviews/decision", instanceApi.DecideModelReview)
}
