package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"rockets/internal/adapter/httpapi"
	"rockets/internal/adapter/persistence"
	"rockets/internal/adapter/persistence/migrations"
	"rockets/internal/logging"
	"rockets/internal/telemetry"
	"rockets/internal/usecase"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/joho/godotenv"
)

const (
	defaultDatabaseURL = "postgres://rockets:rockets@localhost:5432/rockets?sslmode=disable"
	defaultPort        = "8088"
	shutdownTimeout    = 15 * time.Second
	flushTimeout       = 5 * time.Second
	serviceName        = "rockets-api"
)

type config struct {
	databaseURL    string
	port           string
	migrateOnStart bool
}

func main() {
	envErr := godotenv.Load()
	shutdownTelemetry, telemetryErr := telemetry.Setup(context.Background(), serviceName)

	var sinks []slog.Handler
	if telemetryErr == nil && telemetry.Enabled() {
		sinks = append(sinks, telemetry.LogHandler(serviceName))
	}
	logging.Setup(serviceName, sinks...)

	if envErr != nil && !errors.Is(envErr, fs.ErrNotExist) {
		slog.Error("api failed to start", "error", envErr)
		os.Exit(1)
	}
	if telemetryErr != nil {
		slog.Error("api failed to start", "error", fmt.Errorf("set up telemetry: %w", telemetryErr))
		os.Exit(1)
	}
	if len(sinks) > 0 {
		slog.Info("telemetry enabled", "endpoint", os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
	}

	err := run()
	flushTelemetry(shutdownTelemetry)
	if err != nil {
		slog.Error("api stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, cfg.databaseURL)
	if err != nil {
		return fmt.Errorf("create database pool: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}

	if cfg.migrateOnStart {
		if err := migrate(ctx, pool); err != nil {
			return err
		}
	}

	store := persistence.NewStore(pool)
	receiver, err := telemetry.NewReceiver(usecase.NewIngester(store))
	if err != nil {
		return fmt.Errorf("instrument ingester: %w", err)
	}
	server := &http.Server{
		Addr:              ":" + cfg.port,
		Handler:           httpapi.NewRouter(receiver, usecase.NewQueries(store), store),
		ReadHeaderTimeout: 5 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		slog.Info("api listening", "addr", server.Addr)
		serveErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve http: %w", err)
		}
		return nil
	case <-ctx.Done():
	}

	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown http: %w", err)
	}
	return nil
}

func flushTelemetry(shutdown telemetry.Shutdown) {
	ctx, cancel := context.WithTimeout(context.Background(), flushTimeout)
	defer cancel()
	if err := shutdown(ctx); err != nil {
		slog.Error("flush telemetry", "error", err)
	}
}

func migrate(ctx context.Context, pool *pgxpool.Pool) error {
	db := stdlib.OpenDBFromPool(pool)
	defer func() { _ = db.Close() }()
	if err := migrations.Up(ctx, db); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	slog.InfoContext(ctx, "migrations applied")
	return nil
}

func loadConfig() (config, error) {
	cfg := config{
		databaseURL:    envOr("DATABASE_URL", defaultDatabaseURL),
		port:           envOr("PORT", defaultPort),
		migrateOnStart: true,
	}
	if raw, ok := os.LookupEnv("MIGRATE_ON_START"); ok {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return config{}, fmt.Errorf("MIGRATE_ON_START: %w", err)
		}
		cfg.migrateOnStart = enabled
	}
	return cfg, nil
}

func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}
