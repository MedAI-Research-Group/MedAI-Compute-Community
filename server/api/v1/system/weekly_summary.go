package system

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func (b *BaseApi) WeeklySummary(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	secret := os.Getenv("MEDAI_PULSE_SSO_SECRET")
	expected := sha256.Sum256([]byte(secret))
	provided := sha256.Sum256([]byte(c.GetHeader("X-MedAI-SSO-Secret")))
	if len(strings.TrimSpace(secret)) < 32 || subtle.ConstantTimeCompare(expected[:], provided[:]) != 1 {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	var input struct {
		Sub       string `json:"sub"`
		Workspace int64  `json:"workspace_id"`
		Version   uint64 `json:"session_version"`
		After     uint   `json:"after"`
		Week      string `json:"week_start"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	if c.ShouldBindJSON(&input) != nil || !ssoSubjectPattern.MatchString(input.Sub) || input.Workspace <= 0 {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 1500*time.Millisecond)
	defer cancel()
	var summary instance.WeekSummary
	err := global.GVA_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		summary, err = instance.WeeklySummaryPage(tx, input.Sub, strconv.FormatInt(input.Workspace, 10), input.Version, input.Week, time.Now(), input.After)
		return err
	})
	if errors.Is(err, instance.ErrWeeklyScope) || errors.Is(err, gorm.ErrRecordNotFound) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	if err != nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	response.OkWithData(summary, c)
}
