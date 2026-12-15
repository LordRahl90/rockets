package persistence

import (
	"testing"

	"rockets/internal/adapter/persistence/migrations"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrationsUpDownUp(t *testing.T) {
	newTestStore(t)
	ctx := t.Context()

	assert.Equal(t, int64(2), version(t))

	require.NoError(t, migrations.DownTo(ctx, testDB, 0))
	assert.Equal(t, int64(0), version(t))
	var exists bool
	require.NoError(t, testDB.QueryRowContext(ctx, "SELECT to_regclass('rockets') IS NOT NULL").Scan(&exists))
	assert.False(t, exists, "rockets table still exists after down")

	require.NoError(t, migrations.Up(ctx, testDB))
	assert.Equal(t, int64(2), version(t))

	require.NoError(t, migrations.Redo(ctx, testDB))
	assert.Equal(t, int64(2), version(t))

	statuses, err := migrations.Status(ctx, testDB)
	require.NoError(t, err)
	got := make([]migrationState, 0, len(statuses))
	for _, status := range statuses {
		got = append(got, migrationState{
			Version: status.Source.Version,
			State:   status.State,
		})
	}
	want := []migrationState{
		{
			Version: 1,
			State:   goose.StateApplied,
		},
		{
			Version: 2,
			State:   goose.StateApplied,
		},
	}
	assert.Equal(t, want, got)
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
	var got []messageRow
	for rows.Next() {
		var row messageRow
		require.NoError(t, rows.Scan(&row.Number, &row.Kind, &row.State))
		got = append(got, row)
	}
	require.NoError(t, rows.Err())
	want := []messageRow{
		{
			Number: 2,
			Kind:   "RocketMissionChanged",
			State:  "pending",
		},
		{
			Number: 3,
			Kind:   "RocketSpeedIncreased",
			State:  "pending",
		},
	}
	assert.Equal(t, want, got)

	require.NoError(t, migrations.DownTo(ctx, testDB, 1))
	var numbers string
	err = testDB.QueryRowContext(ctx, "SELECT string_agg(m -> 'metadata' ->> 'messageNumber', ',') FROM rockets, jsonb_array_elements(pending) AS m WHERE channel = $1", channel).
		Scan(&numbers)
	require.NoError(t, err)
	assert.Equal(t, "2,3", numbers)
	require.NoError(t, migrations.Up(ctx, testDB))
}

func version(t *testing.T) int64 {
	t.Helper()
	got, err := migrations.Version(t.Context(), testDB)
	require.NoError(t, err)
	return got
}

type migrationState struct {
	Version int64
	State   goose.State
}

type messageRow struct {
	Number int64
	Kind   string
	State  string
}
