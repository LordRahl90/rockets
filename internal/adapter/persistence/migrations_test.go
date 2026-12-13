package persistence

import (
	"fmt"
	"slices"
	"testing"

	"rockets/internal/adapter/persistence/migrations"

	"github.com/pressly/goose/v3"
)

func TestMigrationsUpDownUp(t *testing.T) {
	newTestStore(t)
	ctx := t.Context()

	assertVersion(t, 2)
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
	assertVersion(t, 2)
	if err := migrations.Redo(ctx, testDB); err != nil {
		t.Fatalf("redo: %v", err)
	}
	assertVersion(t, 2)

	statuses, err := migrations.Status(ctx, testDB)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if len(statuses) != 2 {
		t.Fatalf("unexpected status: %+v", statuses)
	}
	for _, status := range statuses {
		if status.State != goose.StateApplied {
			t.Fatalf("unexpected status: %+v", statuses)
		}
	}
}

func TestMigrationMovesPendingMessages(t *testing.T) {
	newTestStore(t)
	ctx := t.Context()
	channel := "f1a2c3d4-0000-4000-8000-000000000009"
	pending := `[
		{"metadata": {"channel": "` + channel + `", "messageNumber": 3, "messageTime": "2026-12-01T10:00:03Z", "messageType": "RocketSpeedIncreased"}, "message": {"by": 300}},
		{"metadata": {"channel": "` + channel + `", "messageNumber": 2, "messageTime": "2026-12-01T10:00:02Z", "messageType": "RocketMissionChanged"}, "message": {"newMission": "SHUTTLE_MIR"}}
	]`

	if err := migrations.DownTo(ctx, testDB, 1); err != nil {
		t.Fatalf("down to 1: %v", err)
	}
	if _, err := testDB.ExecContext(ctx, "INSERT INTO rockets (channel, pending) VALUES ($1, $2)", channel, pending); err != nil {
		t.Fatalf("insert rocket with pending messages: %v", err)
	}
	if err := migrations.Up(ctx, testDB); err != nil {
		t.Fatalf("up: %v", err)
	}

	rows, err := testDB.QueryContext(ctx, "SELECT message_number, message_type, state FROM rocket_messages WHERE channel = $1 ORDER BY message_number", channel)
	if err != nil {
		t.Fatalf("query rocket_messages: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var number int64
		var kind, state string
		if err := rows.Scan(&number, &kind, &state); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got = append(got, fmt.Sprintf("%d %s %s", number, kind, state))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	want := []string{"2 RocketMissionChanged pending", "3 RocketSpeedIncreased pending"}
	if !slices.Equal(got, want) {
		t.Fatalf("rocket_messages = %v, want %v", got, want)
	}

	if err := migrations.DownTo(ctx, testDB, 1); err != nil {
		t.Fatalf("down to 1: %v", err)
	}
	var numbers string
	err = testDB.QueryRowContext(ctx, "SELECT string_agg(m -> 'metadata' ->> 'messageNumber', ',') FROM rockets, jsonb_array_elements(pending) AS m WHERE channel = $1", channel).Scan(&numbers)
	if err != nil {
		t.Fatalf("read pending after down: %v", err)
	}
	if numbers != "2,3" {
		t.Errorf("pending after down = %q, want 2,3", numbers)
	}
	if err := migrations.Up(ctx, testDB); err != nil {
		t.Fatalf("up: %v", err)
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
