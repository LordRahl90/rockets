package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

const healthTimeout = 2 * time.Second

// @Summary	Check that the service can reach its database
// @Tags		health
// @Produce	json
// @Success	200	{object}	healthResponse
// @Failure	503	{object}	healthResponse
// @Router		/healthz [get]
func (h handlers) healthz(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), healthTimeout)
	defer cancel()
	if err := h.health.Ping(ctx); err != nil {
		slog.ErrorContext(ctx, "health check failed", "error", err)
		c.JSON(http.StatusServiceUnavailable, healthResponse{Status: healthUnavailable})
		return
	}
	c.JSON(http.StatusOK, healthResponse{Status: healthOK})
}
