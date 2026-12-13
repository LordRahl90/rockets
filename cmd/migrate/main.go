package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"rockets/internal/adapter/persistence/migrations"
	"rockets/internal/logging"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/joho/godotenv"
)

const (
	defaultDatabaseURL = "postgres://rockets:rockets@localhost:5432/rockets?sslmode=disable"
	usage              = "usage: migrate up | down | down-to <version> | redo | status | version"
)

var errUsage = errors.New(usage)

func main() {
	envErr := loadDotEnv()
	logging.Setup("rockets-migrate")
	if envErr != nil {
		slog.Error("migrate failed to start", "error", envErr)
		os.Exit(1)
	}
	if err := run(os.Args[1:]); err != nil {
		slog.Error("migrate failed", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	url := os.Getenv("DATABASE_URL")
	if url == "" {
		url = defaultDatabaseURL
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = db.Close() }()

	switch args[0] {
	case "up":
		return report(ctx, db, migrations.Up(ctx, db))
	case "down":
		return report(ctx, db, migrations.Down(ctx, db))
	case "redo":
		return report(ctx, db, migrations.Redo(ctx, db))
	case "down-to":
		if len(args) < 2 {
			return errUsage
		}
		version, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil {
			return fmt.Errorf("version %q: %w", args[1], err)
		}
		return report(ctx, db, migrations.DownTo(ctx, db, version))
	case "status":
		return status(ctx, db)
	case "version":
		return report(ctx, db, nil)
	default:
		return errUsage
	}
}

func report(ctx context.Context, db *sql.DB, err error) error {
	if err != nil {
		return err
	}
	version, err := migrations.Version(ctx, db)
	if err != nil {
		return err
	}
	slog.InfoContext(ctx, "database version", "version", version)
	return nil
}

func status(ctx context.Context, db *sql.DB) error {
	statuses, err := migrations.Status(ctx, db)
	if err != nil {
		return err
	}
	for _, s := range statuses {
		slog.InfoContext(ctx, "migration",
			"version", s.Source.Version,
			"file", s.Source.Path,
			"state", string(s.State),
			"appliedAt", s.AppliedAt,
		)
	}
	return nil
}

func loadDotEnv() error {
	if err := godotenv.Load(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("load .env: %w", err)
	}
	return nil
}
