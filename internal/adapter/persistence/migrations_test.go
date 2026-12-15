package persistence

import (
	"fmt"
	"testing"

	"rockets/internal/adapter/persistence/migrations"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrationsUpDownUp(t *testing.T) {
	newTestStore(t)
	ctx := t.Context()

	assertVersion(t, 2)
	require.NoError(t, migrations.DownTo(ctx, testDB, 0))
	assertVersion(t, 0)
	var exists bool
	require.NoError(t, testDB.QueryRowContext(ctx, "SELECT to_regclass('rockets') IS NOT NULL").Scan(&exists))
	require.False(t, exists, "rockets table still exists after down")
	require.NoError(t, migrations.Up(ctx, testDB))
	assertVersion(t, 2)
	require.NoError(t, migrations.Redo(ctx, testDB))
	assertVersion(t, 2)

	statuses, err := migrations.Status(ctx, testDB)
	require.NoError(t, err)
	require.Len(t, statuses, 2)
	for _, status := range statuses {
		assert.Equalf(t, goose.StateApplied, status.State, "migration %d", status.Source.Version)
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

	require.NoError(t, migrations.DownTo(ctx, testDB, 1))
	_, err := testDB.ExecContext(ctx, "INSERT INTO rockets (channel, pending) VALUES ($1, $2)", channel, pending)
	require.NoError(t, err)
	require.NoError(t, migrations.Up(ctx, testDB))

	rows, err := testDB.QueryContext(
		ctx,
		"SELECT message_number, message_type, state FROM rocket_messages WHERE channel = $1 ORDER BY message_number",
		channel,
	)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var number int64
		var kind, state string
		require.NoError(t, rows.Scan(&number, &kind, &state))
		got = append(got, fmt.Sprintf("%d %s %s", number, kind, state))
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"2 RocketMissionChanged pending", "3 RocketSpeedIncreased pending"}, got)

	require.NoError(t, migrations.DownTo(ctx, testDB, 1))
	var numbers string
	err = testDB.QueryRowContext(ctx, "SELECT string_agg(m -> 'metadata' ->> 'messageNumber', ',') FROM rockets, jsonb_array_elements(pending) AS m WHERE channel = $1", channel).
		Scan(&numbers)
	require.NoError(t, err)
	assert.Equal(t, "2,3", numbers)
	require.NoError(t, migrations.Up(ctx, testDB))
}

func assertVersion(t *testing.T, want int64) {
	t.Helper()
	got, err := migrations.Version(t.Context(), testDB)
	require.NoError(t, err)
	require.Equal(t, want, got)
}
