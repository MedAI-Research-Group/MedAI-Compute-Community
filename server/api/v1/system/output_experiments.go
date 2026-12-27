package system

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	service "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func (b *BaseApi) OutputExperiments(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	secret := os.Getenv("MEDAI_PULSE_SSO_SECRET")
	provided := sha256.Sum256([]byte(c.GetHeader("X-MedAI-SSO-Secret")))
	expected := sha256.Sum256([]byte(secret))
	if len(strings.TrimSpace(secret)) < 32 || subtle.ConstantTimeCompare(provided[:], expected[:]) != 1 {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	var q service.OutputQuery
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&q) != nil || decoder.Decode(new(any)) != io.EOF || !ssoSubjectPattern.MatchString(q.Viewer) || !ssoSubjectPattern.MatchString(q.Owner) || len(q.Runs) > 50 {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	workspace, err := strconv.ParseUint(q.Workspace, 10, 63)
	if err != nil || workspace == 0 || strconv.FormatUint(workspace, 10) != q.Workspace {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	for _, run := range q.Runs {
		id, err := uuid.Parse(run)
		if err != nil || id.String() != run {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 1500*time.Millisecond)
	defer cancel()
	rows, err := service.OutputExperiments(global.GVA_DB.WithContext(ctx), q)
	if errors.Is(err, service.ErrGPUReportDenied) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	if err != nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	response.OkWithData(rows, c)
}
