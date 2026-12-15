package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	_ "rockets/internal/adapter/httpapi/docs"
	"rockets/internal/app"
	"rockets/internal/domain/rocket"

	"github.com/gin-gonic/gin"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
)

const requestTimeout = 10 * time.Second

type receiver interface {
	Receive(ctx context.Context, e rocket.Event) (rocket.Outcome, error)
}

type rocketQueries interface {
	Get(ctx context.Context, channel rocket.Channel) (rocket.Snapshot, error)
	List(ctx context.Context, opts app.ListOptions) ([]rocket.Snapshot, error)
	Messages(ctx context.Context, channel rocket.Channel, page app.Page) (app.MessagePage, error)
}

type handlers struct {
	receiver receiver
	queries  rocketQueries
}

// @title			Rockets API
// @version		1.0
// @description	Ingests rocket telemetry messages and serves the current state of each rocket.
// @BasePath		/
func NewRouter(r receiver, q rocketQueries) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	h := handlers{receiver: r, queries: q}

	router := gin.New()
	router.Use(gin.Recovery(), logRequests(), timeoutRequests(requestTimeout))

	router.POST("/messages", h.receiveMessage)
	router.GET("/rockets", h.listRockets)
	router.GET("/rockets/:channel", h.getRocket)
	router.GET("/rockets/:channel/messages", h.listRocketMessages)
	router.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))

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
