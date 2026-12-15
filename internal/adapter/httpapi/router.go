package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"rockets/internal/domain/rocket"
	"rockets/internal/usecase"

	"github.com/gin-gonic/gin"
)

const requestTimeout = 10 * time.Second

// external receiver port
type receiver interface {
	Receive(ctx context.Context, e rocket.Event) (rocket.Outcome, error)
}

// persistence ports
type rocketQueries interface {
	Get(ctx context.Context, channel rocket.Channel) (rocket.Snapshot, error)
	List(ctx context.Context, opts usecase.ListOptions) ([]rocket.Snapshot, error)
	Messages(ctx context.Context, channel rocket.Channel, page usecase.Page) (usecase.MessagePage, error)
}

type healthChecker interface {
	Ping(ctx context.Context) error
}

type handlers struct {
	receiver receiver
	queries  rocketQueries
	health   healthChecker
}

// @title			Rockets API
// @version		1.0
// @description	Ingests rocket telemetry messages and serves the current state of each rocket while also exposing endpoints for historical messages for each rocket
// @BasePath		/
func NewRouter(r receiver, q rocketQueries, hc healthChecker) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	h := handlers{receiver: r, queries: q, health: hc}

	router := gin.New()
	router.Use(gin.Recovery(), logRequests(), timeoutRequests(requestTimeout))

	router.POST("/messages", h.receiveMessage)
	router.GET("/rockets", h.listRockets)
	router.GET("/rockets/:channel", h.getRocket)
	router.GET("/rockets/:channel/messages", h.listRocketMessages)
	router.GET("/healthz", h.healthz)
	router.GET("/docs", apiReference)
	router.GET("/docs/swagger.json", apiSpec)
	router.GET("/swagger/*any", redirectToDocs)

	return router
}

func logRequests() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		status := c.Writer.Status()
		level := slog.LevelDebug
		switch {
		case status >= http.StatusInternalServerError:
			level = slog.LevelError
		case status >= http.StatusBadRequest:
			level = slog.LevelWarn
		}
		slog.Log(c.Request.Context(), level, "http request",
			"ip", c.ClientIP(),
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", status,
			"latency", time.Since(start),
		)
	}
}

func timeoutRequests(timeout time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}
