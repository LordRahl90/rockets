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
	"rockets/internal/usecase"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/joho/godotenv"
)

const (
	defaultDatabaseURL = "postgres://rockets:rockets@localhost:5432/rockets?sslmode=disable"
	defaultPort        = "8088"
	shutdownTimeout    = 15 * time.Second
)

type config struct {
	databaseURL    string
	port           string
	migrateOnStart bool
}

func main() {
	envErr := godotenv.Load()
	logging.Setup("rockets-api")
	if envErr != nil && !errors.Is(envErr, fs.ErrNotExist) {
		slog.Error("api failed to start", "error", envErr)
		os.Exit(1)
	}
	if err := run(); err != nil {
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
	server := &http.Server{
		Addr: ":" + cfg.port,
		Handler: httpapi.NewRouter(
			usecase.NewIngester(store),
			usecase.NewQueries(store), store),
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

func migrate(ctx context.Context, pool *pgxpool.Pool) (err error) {
	db := stdlib.OpenDBFromPool(pool)
	defer func() {
		if closeErr := db.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close migration connection: %w", closeErr)
		}
	}()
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
