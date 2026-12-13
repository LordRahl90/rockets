package persistence

import (
	"testing"

	"rockets/internal/adapter/persistence/migrations"

	"github.com/pressly/goose/v3"
)

func TestMigrationsUpDownUp(t *testing.T) {
	newTestStore(t)
	ctx := t.Context()

	assertVersion(t, 1)
	if err := migrations.DownTo(ctx, testDB, 0); err != nil {
		t.Fatalf("down to 0: %v", err)
	}
	assertVersion(t, 0)
	var exists bool
	if err := testDB.QueryRowContext(ctx, "SELECT to_regclass('rockets') IS NOT NULL").Scan(&exists); err != nil {
		t.Fatalf("check table: %v", err)
	}
	if exists {
		t.Fatal("rockets table still exists after down")
	}
	if err := migrations.Up(ctx, testDB); err != nil {
		t.Fatalf("up: %v", err)
	}
	assertVersion(t, 1)
	if err := migrations.Redo(ctx, testDB); err != nil {
		t.Fatalf("redo: %v", err)
	}
	assertVersion(t, 1)

	statuses, err := migrations.Status(ctx, testDB)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if len(statuses) != 1 || statuses[0].State != goose.StateApplied {
		t.Fatalf("unexpected status: %+v", statuses)
	}
}

func assertVersion(t *testing.T, want int64) {
	t.Helper()
	got, err := migrations.Version(t.Context(), testDB)
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	if got != want {
		t.Fatalf("version = %d, want %d", got, want)
	}
}
