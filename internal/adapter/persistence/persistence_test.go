package persistence

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"testing"

	"rockets/internal/adapter/persistence/migrations"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

var (
	testPool *pgxpool.Pool
	testDB   *sql.DB
)

func TestMain(m *testing.M) {
	code, err := run(m)
	if err != nil {
		_, err := fmt.Fprintln(os.Stderr, err)
		if err != nil {
			log.Fatal(err)
		}
	}
	os.Exit(code)
}

func run(m *testing.M) (int, error) {
	ctx := context.Background()
	container, err := postgres.Run(ctx, "postgres:17",
		postgres.WithDatabase("rockets"),
		postgres.WithUsername("rockets"),
		postgres.WithPassword("rockets"),
		postgres.BasicWaitStrategies(),
	)
	defer func() {
		_ = testcontainers.TerminateContainer(container)
	}()
	if err != nil {
		return 0, fmt.Errorf("start postgres: %w", err)
	}
	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return 0, fmt.Errorf("postgres connection string: %w", err)
	}
	testPool, err = pgxpool.New(ctx, dsn)
	if err != nil {
		return 0, fmt.Errorf("open pool: %w", err)
	}
	defer testPool.Close()
	testDB = stdlib.OpenDBFromPool(testPool)
	defer func() {
		_ = testDB.Close()
	}()
	if err := migrations.Up(ctx, testDB); err != nil {
		return 0, err
	}
	return m.Run(), nil
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	_, err := testPool.Exec(t.Context(), "TRUNCATE rockets CASCADE")
	require.NoError(t, err)
	return NewStore(testPool)
}
