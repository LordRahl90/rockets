package persistence

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"rockets/internal/domain/rocket"
	"rockets/internal/usecase"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var baseTime = time.Date(2026, time.December, 1, 10, 0, 0, 0, time.UTC)

func TestUpdateConcurrentSerializes(t *testing.T) {
	s := newTestStore(t)
	channel := rocket.Channel("193270a9-c9cf-404a-8f83-838e71d9ae67")
	record(t, s, launched(channel, 1, "Falcon-9", 500, "ARTEMIS"))

	var wg sync.WaitGroup
	errs := make(chan error, 50)
	for n := rocket.MessageNumber(2); n <= 51; n++ {
		wg.Go(func() {
			err := s.Update(t.Context(), channel, func(r *rocket.Rocket) (rocket.Result, error) {
				return r.Record(increased(channel, n, 1))
			})
			if err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	want := rocket.Snapshot{
		Channel:     channel,
		Status:      rocket.StatusInFlight,
		Type:        "Falcon-9",
		Speed:       550,
		Mission:     "ARTEMIS",
		LaunchedAt:  meta(channel, 1).Time,
		UpdatedAt:   meta(channel, 51).Time,
		LastApplied: 51,
	}
	assert.Equal(t, want, get(t, s, channel))
}

func TestUpdateLockTimeout(t *testing.T) {
	s := newTestStore(t)
	s.lockTimeout = 200 * time.Millisecond
	channel := rocket.Channel("b1a2c3d4-0000-4000-8000-000000000001")
	record(t, s, launched(channel, 1, "Falcon-9", 500, "ARTEMIS"))

	holder, err := testPool.Begin(t.Context())
	require.NoError(t, err)
	defer func() {
		_ = holder.Rollback(context.Background())
	}()
	_, err = holder.Exec(t.Context(), "SELECT 1 FROM rockets WHERE channel = $1 FOR UPDATE", channel.String())
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	called := false
	started := time.Now()
	err = s.Update(ctx, channel, func(*rocket.Rocket) (rocket.Result, error) {
		called = true
		return rocket.Result{}, nil
	})
	elapsed := time.Since(started)

	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, "55P03", pgErr.Code)
	assert.False(t, called, "fn was called without the lock")
	assert.LessOrEqual(t, elapsed, 5*time.Second)
}

func TestUpdateFnErrorLeavesRowUnchanged(t *testing.T) {
	s := newTestStore(t)
	channel := rocket.Channel("c1a2c3d4-0000-4000-8000-000000000002")
	record(t, s, launched(channel, 1, "Falcon-9", 500, "ARTEMIS"))

	failure := errors.New("boom")
	err := s.Update(t.Context(), channel, func(r *rocket.Rocket) (rocket.Result, error) {
		if _, err := r.Record(increased(channel, 2, 1000)); err != nil {
			return rocket.Result{}, err
		}
		return rocket.Result{}, failure
	})
	require.ErrorIs(t, err, failure)

	want := rocket.Snapshot{
		Channel:     channel,
		Status:      rocket.StatusInFlight,
		Type:        "Falcon-9",
		Speed:       500,
		Mission:     "ARTEMIS",
		LaunchedAt:  meta(channel, 1).Time,
		UpdatedAt:   meta(channel, 1).Time,
		LastApplied: 1,
	}
	assert.Equal(t, want, get(t, s, channel))
}

func TestUpdateShuffledDeliveryMatchesInOrder(t *testing.T) {
	channel := rocket.Channel("d1a2c3d4-0000-4000-8000-000000000003")
	events := flight(channel)
	want := flownSnapshot(channel)

	tests := []struct {
		name     string
		delivery []rocket.MessageNumber
	}{
		{
			"in order",
			[]rocket.MessageNumber{
				1,
				2,
				3,
				4,
				5,
				6,
				7,
			},
		},
		{
			"reversed",
			[]rocket.MessageNumber{
				7,
				6,
				5,
				4,
				3,
				2,
				1,
			},
		},
		{
			"shuffled a",
			[]rocket.MessageNumber{
				2,
				5,
				1,
				3,
				7,
				4,
				6,
			},
		},
		{
			"shuffled b",
			[]rocket.MessageNumber{
				6,
				7,
				2,
				5,
				1,
				3,
				4,
			},
		},
		{
			"shuffled c",
			[]rocket.MessageNumber{
				5,
				6,
				3,
				4,
				2,
				1,
				7,
			},
		},
		{
			"shuffled d",
			[]rocket.MessageNumber{
				6,
				3,
				5,
				4,
				7,
				2,
				1,
			},
		},
		{
			"shuffled e",
			[]rocket.MessageNumber{
				6,
				1,
				7,
				2,
				4,
				5,
				3,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestStore(t)
			recordNumbers(t, s, events, tt.delivery)

			assert.Equal(t, want, get(t, s, channel))
		})
	}
}

func TestUpdatePendingSurvivesBetweenCalls(t *testing.T) {
	s := newTestStore(t)
	channel := rocket.Channel("e1a2c3d4-0000-4000-8000-000000000004")
	recordNumbers(t, s, flight(channel), []rocket.MessageNumber{
		2,
		3,
		4,
		5,
		6,
		7,
	})

	var restored rocket.Snapshot
	err := s.Update(t.Context(), channel, func(r *rocket.Rocket) (rocket.Result, error) {
		restored = r.Snapshot()
		return rocket.Result{}, nil
	})
	require.NoError(t, err)

	wantRestored := rocket.Snapshot{
		Channel: channel,
		Status:  rocket.StatusAwaitingLaunch,
		Pending: []rocket.Event{
			increased(channel, 2, 3000),
			decreased(channel, 3, 1200),
			missionChanged(channel, 4, "SHUTTLE_MIR"),
			increased(channel, 5, 700),
			exploded(channel, 6, "PRESSURE_VESSEL_FAILURE"),
			increased(channel, 7, 100),
		},
	}
	assert.Equal(t, wantRestored, restored)

	record(t, s, launched(channel, 1, "Falcon-9", 500, "ARTEMIS"))
	assert.Equal(t, flownSnapshot(channel), get(t, s, channel))
}

func TestGetNotFound(t *testing.T) {
	awaiting := rocket.Channel("f1a2c3d4-0000-4000-8000-000000000005")

	tests := []struct {
		name    string
		given   []rocket.Event
		channel rocket.Channel
	}{
		{
			"unknown",
			[]rocket.Event{
				increased(awaiting, 2, 10),
			},
			"f1a2c3d4-0000-4000-8000-000000000099",
		},
		{
			"awaiting launch",
			[]rocket.Event{
				increased(awaiting, 2, 10),
			},
			awaiting,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestStore(t)
			recordAll(t, s, tt.given)

			_, err := s.Get(t.Context(), tt.channel)
			require.ErrorIs(t, err, usecase.ErrNotFound)
		})
	}
}

func TestListSorting(t *testing.T) {
	const (
		vegaChannel   = rocket.Channel("1a000000-0000-4000-8000-000000000000")
		falconChannel = rocket.Channel("2b000000-0000-4000-8000-000000000000")
		soyuzChannel  = rocket.Channel("3c000000-0000-4000-8000-000000000000")
		arianeChannel = rocket.Channel("4d000000-0000-4000-8000-000000000000")
	)
	given := []rocket.Event{
		rocket.Launched{
			Metadata:    metaAt(soyuzChannel, 1, 4*time.Hour),
			Type:        "Soyuz",
			LaunchSpeed: 900,
			Mission:     "Columbia",
		},
		rocket.Launched{
			Metadata:    metaAt(vegaChannel, 1, 2*time.Hour),
			Type:        "Vega",
			LaunchSpeed: 100,
			Mission:     "Apollo",
		},
		rocket.Exploded{
			Metadata: metaAt(vegaChannel, 2, 2*time.Hour+time.Minute),
			Reason:   "BOOM",
		},
		rocket.Launched{
			Metadata:    metaAt(arianeChannel, 1, time.Hour),
			Type:        "Ariane",
			LaunchSpeed: 400,
			Mission:     "Dragon",
		},
		rocket.Exploded{
			Metadata: metaAt(arianeChannel, 2, time.Hour+time.Minute),
			Reason:   "BOOM",
		},
		rocket.Launched{
			Metadata:    metaAt(falconChannel, 1, 3*time.Hour),
			Type:        "Falcon",
			LaunchSpeed: 700,
			Mission:     "Bravo",
		},
		increased("00000000-0000-4000-8000-000000000000", 2, 1),
	}
	vega := rocket.Snapshot{
		Channel:         vegaChannel,
		Status:          rocket.StatusExploded,
		Type:            "Vega",
		Speed:           100,
		Mission:         "Apollo",
		ExplosionReason: "BOOM",
		LaunchedAt:      baseTime.Add(2 * time.Hour),
		UpdatedAt:       baseTime.Add(2*time.Hour + time.Minute),
		LastApplied:     2,
	}
	falcon := rocket.Snapshot{
		Channel:     falconChannel,
		Status:      rocket.StatusInFlight,
		Type:        "Falcon",
		Speed:       700,
		Mission:     "Bravo",
		LaunchedAt:  baseTime.Add(3 * time.Hour),
		UpdatedAt:   baseTime.Add(3 * time.Hour),
		LastApplied: 1,
	}
	soyuz := rocket.Snapshot{
		Channel:     soyuzChannel,
		Status:      rocket.StatusInFlight,
		Type:        "Soyuz",
		Speed:       900,
		Mission:     "Columbia",
		LaunchedAt:  baseTime.Add(4 * time.Hour),
		UpdatedAt:   baseTime.Add(4 * time.Hour),
		LastApplied: 1,
	}
	ariane := rocket.Snapshot{
		Channel:         arianeChannel,
		Status:          rocket.StatusExploded,
		Type:            "Ariane",
		Speed:           400,
		Mission:         "Dragon",
		ExplosionReason: "BOOM",
		LaunchedAt:      baseTime.Add(time.Hour),
		UpdatedAt:       baseTime.Add(time.Hour + time.Minute),
		LastApplied:     2,
	}

	tests := []struct {
		name string
		opts usecase.ListOptions
		want []rocket.Snapshot
	}{
		{
			"channel ascending",
			usecase.ListOptions{
				Sort:  usecase.SortByChannel,
				Order: usecase.Ascending,
			},
			[]rocket.Snapshot{
				vega,
				falcon,
				soyuz,
				ariane,
			},
		},
		{
			"channel descending",
			usecase.ListOptions{
				Sort:  usecase.SortByChannel,
				Order: usecase.Descending,
			},
			[]rocket.Snapshot{
				ariane,
				soyuz,
				falcon,
				vega,
			},
		},
		{
			"type ascending",
			usecase.ListOptions{
				Sort:  usecase.SortByType,
				Order: usecase.Ascending,
			},
			[]rocket.Snapshot{
				ariane,
				falcon,
				soyuz,
				vega,
			},
		},
		{
			"type descending",
			usecase.ListOptions{
				Sort:  usecase.SortByType,
				Order: usecase.Descending,
			},
			[]rocket.Snapshot{
				vega,
				soyuz,
				falcon,
				ariane,
			},
		},
		{
			"speed ascending",
			usecase.ListOptions{
				Sort:  usecase.SortBySpeed,
				Order: usecase.Ascending,
			},
			[]rocket.Snapshot{
				vega,
				ariane,
				falcon,
				soyuz,
			},
		},
		{
			"speed descending",
			usecase.ListOptions{
				Sort:  usecase.SortBySpeed,
				Order: usecase.Descending,
			},
			[]rocket.Snapshot{
				soyuz,
				falcon,
				ariane,
				vega,
			},
		},
		{
			"mission ascending",
			usecase.ListOptions{
				Sort:  usecase.SortByMission,
				Order: usecase.Ascending,
			},
			[]rocket.Snapshot{
				vega,
				falcon,
				soyuz,
				ariane,
			},
		},
		{
			"mission descending",
			usecase.ListOptions{
				Sort:  usecase.SortByMission,
				Order: usecase.Descending,
			},
			[]rocket.Snapshot{
				ariane,
				soyuz,
				falcon,
				vega,
			},
		},
		{
			"status ascending",
			usecase.ListOptions{
				Sort:  usecase.SortByStatus,
				Order: usecase.Ascending,
			},
			[]rocket.Snapshot{
				vega,
				ariane,
				falcon,
				soyuz,
			},
		},
		{
			"status descending",
			usecase.ListOptions{
				Sort:  usecase.SortByStatus,
				Order: usecase.Descending,
			},
			[]rocket.Snapshot{
				falcon,
				soyuz,
				vega,
				ariane,
			},
		},
		{
			"launchedAt ascending",
			usecase.ListOptions{
				Sort:  usecase.SortByLaunchedAt,
				Order: usecase.Ascending,
			},
			[]rocket.Snapshot{
				ariane,
				vega,
				falcon,
				soyuz,
			},
		},
		{
			"launchedAt descending",
			usecase.ListOptions{
				Sort:  usecase.SortByLaunchedAt,
				Order: usecase.Descending,
			},
			[]rocket.Snapshot{
				soyuz,
				falcon,
				vega,
				ariane,
			},
		},
	}

	every := make([]usecase.ListOptions, 0, 2*len(usecase.SortFields))
	for _, field := range usecase.SortFields {
		every = append(every,
			usecase.ListOptions{
				Sort:  field,
				Order: usecase.Ascending,
			},
			usecase.ListOptions{
				Sort:  field,
				Order: usecase.Descending,
			},
		)
	}
	covered := make([]usecase.ListOptions, 0, len(tests))
	for _, tt := range tests {
		covered = append(covered, tt.opts)
	}
	require.ElementsMatch(t, every, covered, "test must cover every sort field and order")

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestStore(t)
			recordAll(t, s, given)

			got, err := s.List(t.Context(), tt.opts)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestMessagesRecordEveryMessageOnceWithItsState(t *testing.T) {
	s := newTestStore(t)
	channel := rocket.Channel("a2a2c3d4-0000-4000-8000-000000000010")
	events := flight(channel)

	recordNumbers(t, s, events, []rocket.MessageNumber{
		3,
		2,
		2,
	})

	pending := messages(t, s, channel)
	assertPendingTimes(t, pending)
	wantPending := []usecase.MessageRecord{
		{
			Event: increased(channel, 2, 3000),
			State: usecase.MessagePending,
		},
		{
			Event: decreased(channel, 3, 1200),
			State: usecase.MessagePending,
		},
	}
	assert.Equal(t, wantPending, withoutTimes(pending))

	recordNumbers(t, s, events, []rocket.MessageNumber{
		4,
		5,
		6,
		7,
		1,
		1,
	})

	all := messages(t, s, channel)
	assertProcessedTimes(t, all)
	wantAll := []usecase.MessageRecord{
		{
			Event: launched(channel, 1, "Falcon-9", 500, "ARTEMIS"),
			State: usecase.MessageApplied,
		},
		{
			Event: increased(channel, 2, 3000),
			State: usecase.MessageApplied,
		},
		{
			Event: decreased(channel, 3, 1200),
			State: usecase.MessageApplied,
		},
		{
			Event: missionChanged(channel, 4, "SHUTTLE_MIR"),
			State: usecase.MessageApplied,
		},
		{
			Event: increased(channel, 5, 700),
			State: usecase.MessageApplied,
		},
		{
			Event: exploded(channel, 6, "PRESSURE_VESSEL_FAILURE"),
			State: usecase.MessageApplied,
		},
		{
			Event: increased(channel, 7, 100),
			State: usecase.MessageIgnored,
		},
	}
	assert.Equal(t, wantAll, withoutTimes(all))
}

func TestReplayingMessagesRebuildsRocket(t *testing.T) {
	s := newTestStore(t)
	channel := rocket.Channel("b2a2c3d4-0000-4000-8000-000000000011")
	recordNumbers(t, s, flight(channel), []rocket.MessageNumber{
		5,
		4,
		6,
		1,
		6,
		4,
		7,
		2,
		3,
	})

	replayed := rocket.New(channel)
	for _, m := range messages(t, s, channel) {
		_, err := replayed.Record(m.Event)
		require.NoErrorf(t, err, "replay message %d", m.Event.Meta().Number)
	}

	wantStored := flownSnapshot(channel)
	wantReplayed := flownSnapshot(channel)
	wantReplayed.Pending = []rocket.Event{}
	assert.Equal(t, wantStored, get(t, s, channel))
	assert.Equal(t, wantReplayed, replayed.Snapshot())
}

func TestMessagesPagination(t *testing.T) {
	channel := rocket.Channel("c2a2c3d4-0000-4000-8000-000000000012")
	given := []rocket.Event{
		launched(channel, 1, "Falcon-9", 500, "ARTEMIS"),
	}
	for n := rocket.MessageNumber(2); n <= 23; n++ {
		given = append(given, increased(channel, n, 1))
	}

	tests := []struct {
		name string
		page usecase.Page
		want usecase.MessagePage
	}{
		{
			"first page",
			usecase.Page{
				Number: 1,
				Size:   10,
			},
			usecase.MessagePage{
				Records: []usecase.MessageRecord{
					{
						Event: launched(channel, 1, "Falcon-9", 500, "ARTEMIS"),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 2, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 3, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 4, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 5, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 6, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 7, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 8, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 9, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 10, 1),
						State: usecase.MessageApplied,
					},
				},
				Page: usecase.Page{
					Number: 1,
					Size:   10,
				},
				TotalRecords: 23,
			},
		},
		{
			"partial last page",
			usecase.Page{
				Number: 3,
				Size:   10,
			},
			usecase.MessagePage{
				Records: []usecase.MessageRecord{
					{
						Event: increased(channel, 21, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 22, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 23, 1),
						State: usecase.MessageApplied,
					},
				},
				Page: usecase.Page{
					Number: 3,
					Size:   10,
				},
				TotalRecords: 23,
			},
		},
		{
			"page past the end",
			usecase.Page{
				Number: 4,
				Size:   10,
			},
			usecase.MessagePage{
				Records: []usecase.MessageRecord{},
				Page: usecase.Page{
					Number: 4,
					Size:   10,
				},
				TotalRecords: 23,
			},
		},
		{
			"odd page size",
			usecase.Page{
				Number: 2,
				Size:   7,
			},
			usecase.MessagePage{
				Records: []usecase.MessageRecord{
					{
						Event: increased(channel, 8, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 9, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 10, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 11, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 12, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 13, 1),
						State: usecase.MessageApplied,
					},
					{
						Event: increased(channel, 14, 1),
						State: usecase.MessageApplied,
					},
				},
				Page: usecase.Page{
					Number: 2,
					Size:   7,
				},
				TotalRecords: 23,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestStore(t)
			recordAll(t, s, given)

			got, err := s.Messages(t.Context(), channel, tt.page)
			require.NoError(t, err)
			assertProcessedTimes(t, got.Records)
			got.Records = withoutTimes(got.Records)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestPing(t *testing.T) {
	require.NoError(t, newTestStore(t).Ping(t.Context()))

	pool, err := pgxpool.New(t.Context(), testPool.Config().ConnString())
	require.NoError(t, err)
	pool.Close()
	require.Error(t, NewStore(pool).Ping(t.Context()))
}

func record(t *testing.T, s *Store, e rocket.Event) {
	t.Helper()
	err := s.Update(t.Context(), e.Meta().Channel, func(r *rocket.Rocket) (rocket.Result, error) {
		return r.Record(e)
	})
	require.NoErrorf(t, err, "record message %d", e.Meta().Number)
}

func launched(
	channel rocket.Channel,
	number rocket.MessageNumber,
	rocketType string,
	speed rocket.Speed,
	mission string,
) rocket.Event {
	return rocket.Launched{
		Metadata:    meta(channel, number),
		Type:        rocket.RocketType(rocketType),
		LaunchSpeed: speed,
		Mission:     rocket.Mission(mission),
	}
}

func increased(channel rocket.Channel, number rocket.MessageNumber, by rocket.Speed) rocket.Event {
	return rocket.SpeedIncreased{
		Metadata: meta(channel, number),
		By:       by,
	}
}

func meta(channel rocket.Channel, number rocket.MessageNumber) rocket.Metadata {
	return metaAt(channel, number, time.Duration(number)*time.Second)
}

func get(t *testing.T, s *Store, channel rocket.Channel) rocket.Snapshot {
	t.Helper()
	snapshot, err := s.Get(t.Context(), channel)
	require.NoError(t, err)
	return snapshot
}

func flight(channel rocket.Channel) []rocket.Event {
	return []rocket.Event{
		launched(channel, 1, "Falcon-9", 500, "ARTEMIS"),
		increased(channel, 2, 3000),
		decreased(channel, 3, 1200),
		missionChanged(channel, 4, "SHUTTLE_MIR"),
		increased(channel, 5, 700),
		exploded(channel, 6, "PRESSURE_VESSEL_FAILURE"),
		increased(channel, 7, 100),
	}
}

func flownSnapshot(channel rocket.Channel) rocket.Snapshot {
	return rocket.Snapshot{
		Channel:         channel,
		Status:          rocket.StatusExploded,
		Type:            "Falcon-9",
		Speed:           3000,
		Mission:         "SHUTTLE_MIR",
		ExplosionReason: "PRESSURE_VESSEL_FAILURE",
		LaunchedAt:      meta(channel, 1).Time,
		UpdatedAt:       meta(channel, 6).Time,
		LastApplied:     7,
	}
}

func recordNumbers(t *testing.T, s *Store, events []rocket.Event, numbers []rocket.MessageNumber) {
	t.Helper()
	for _, n := range numbers {
		record(t, s, events[n-1])
	}
}

func decreased(channel rocket.Channel, number rocket.MessageNumber, by rocket.Speed) rocket.Event {
	return rocket.SpeedDecreased{
		Metadata: meta(channel, number),
		By:       by,
	}
}

func missionChanged(channel rocket.Channel, number rocket.MessageNumber, mission string) rocket.Event {
	return rocket.MissionChanged{
		Metadata:   meta(channel, number),
		NewMission: rocket.Mission(mission),
	}
}

func exploded(channel rocket.Channel, number rocket.MessageNumber, reason string) rocket.Event {
	return rocket.Exploded{
		Metadata: meta(channel, number),
		Reason:   rocket.ExplosionReason(reason),
	}
}

func recordAll(t *testing.T, s *Store, events []rocket.Event) {
	t.Helper()
	for _, e := range events {
		record(t, s, e)
	}
}

func metaAt(channel rocket.Channel, number rocket.MessageNumber, offset time.Duration) rocket.Metadata {
	return rocket.Metadata{
		Channel: channel,
		Number:  number,
		Time:    baseTime.Add(offset),
	}
}

func messages(t *testing.T, s *Store, channel rocket.Channel) []usecase.MessageRecord {
	t.Helper()
	page, err := s.Messages(t.Context(), channel, usecase.Page{
		Number: 1,
		Size:   usecase.MaxPageSize,
	})
	require.NoError(t, err)
	require.LessOrEqual(t, page.TotalRecords, int64(usecase.MaxPageSize), "messages must fit on one page")
	return page.Records
}

func assertPendingTimes(t *testing.T, records []usecase.MessageRecord) {
	t.Helper()
	for _, r := range records {
		n := r.Event.Meta().Number
		assert.NotZerof(t, r.ReceivedAt, "message %d: receivedAt", n)
		assert.Zerof(t, r.ProcessedAt, "message %d: processedAt", n)
	}
}

func withoutTimes(records []usecase.MessageRecord) []usecase.MessageRecord {
	out := make([]usecase.MessageRecord, 0, len(records))
	for _, r := range records {
		r.ReceivedAt, r.ProcessedAt = time.Time{}, time.Time{}
		out = append(out, r)
	}
	return out
}

func assertProcessedTimes(t *testing.T, records []usecase.MessageRecord) {
	t.Helper()
	for _, r := range records {
		n := r.Event.Meta().Number
		assert.NotZerof(t, r.ReceivedAt, "message %d: receivedAt", n)
		assert.NotZerof(t, r.ProcessedAt, "message %d: processedAt", n)
		assert.Falsef(t, r.ProcessedAt.Before(r.ReceivedAt), "message %d: processedAt before receivedAt", n)
	}
}
