package persistence

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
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

func meta(channel rocket.Channel, number rocket.MessageNumber) rocket.Metadata {
	return rocket.Metadata{Channel: channel, Number: number, Time: baseTime.Add(time.Duration(number) * time.Second)}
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

func record(t *testing.T, s *Store, e rocket.Event) {
	t.Helper()
	err := s.Update(t.Context(), e.Meta().Channel, func(r *rocket.Rocket) (rocket.Result, error) {
		return r.Record(e)
	})
	require.NoErrorf(t, err, "record message %d", e.Meta().Number)
}

func get(t *testing.T, s *Store, channel rocket.Channel) rocket.Snapshot {
	t.Helper()
	snapshot, err := s.Get(t.Context(), channel)
	require.NoError(t, err)
	return snapshot
}

func assertSnapshot(t *testing.T, want, got rocket.Snapshot) {
	t.Helper()
	assert.Equal(t, want.Channel, got.Channel)
	assert.Equal(t, want.Status, got.Status)
	assert.Equal(t, want.Type, got.Type)
	assert.Equal(t, want.Speed, got.Speed)
	assert.Equal(t, want.Mission, got.Mission)
	assert.Equal(t, want.ExplosionReason, got.ExplosionReason)
	assert.WithinDuration(t, want.LaunchedAt, got.LaunchedAt, 0, "launchedAt")
	assert.WithinDuration(t, want.UpdatedAt, got.UpdatedAt, 0, "updatedAt")
	assert.Equal(t, want.LastApplied, got.LastApplied)
	if assert.Len(t, got.Pending, len(want.Pending)) {
		for i := range want.Pending {
			assertEvent(t, want.Pending[i], got.Pending[i])
		}
	}
}

func assertEvent(t *testing.T, want, got rocket.Event) {
	t.Helper()
	require.NotNil(t, got)
	n := want.Meta().Number
	assert.Equalf(t, want.Kind(), got.Kind(), "message %d kind", n)
	assert.Equalf(t, want.Meta().Channel, got.Meta().Channel, "message %d channel", n)
	assert.Equalf(t, want.Meta().Number, got.Meta().Number, "message %d number", n)
	assert.WithinDuration(t, want.Meta().Time, got.Meta().Time, 0, "message %d: time", n)
	switch w := want.(type) {
	case rocket.Launched:
		g, ok := got.(rocket.Launched)
		require.Truef(t, ok, "message %d: got %T, want %T", n, got, want)
		assert.Equalf(t, w.Type, g.Type, "message %d type", n)
		assert.Equalf(t, w.LaunchSpeed, g.LaunchSpeed, "message %d launch speed", n)
		assert.Equalf(t, w.Mission, g.Mission, "message %d mission", n)
	case rocket.SpeedIncreased:
		g, ok := got.(rocket.SpeedIncreased)
		require.Truef(t, ok, "message %d: got %T, want %T", n, got, want)
		assert.Equalf(t, w.By, g.By, "message %d by", n)
	case rocket.SpeedDecreased:
		g, ok := got.(rocket.SpeedDecreased)
		require.Truef(t, ok, "message %d: got %T, want %T", n, got, want)
		assert.Equalf(t, w.By, g.By, "message %d by", n)
	case rocket.MissionChanged:
		g, ok := got.(rocket.MissionChanged)
		require.Truef(t, ok, "message %d: got %T, want %T", n, got, want)
		assert.Equalf(t, w.NewMission, g.NewMission, "message %d new mission", n)
	case rocket.Exploded:
		g, ok := got.(rocket.Exploded)
		require.Truef(t, ok, "message %d: got %T, want %T", n, got, want)
		assert.Equalf(t, w.Reason, g.Reason, "message %d reason", n)
	default:
		require.Failf(t, "unknown event type", "message %d: %T", n, want)
	}
}

func flight(channel rocket.Channel) []rocket.Event {
	return []rocket.Event{
		launched(channel, 1, "Falcon-9", 500, "ARTEMIS"),
		rocket.SpeedIncreased{Metadata: meta(channel, 2), By: 3000},
		rocket.SpeedDecreased{Metadata: meta(channel, 3), By: 1200},
		rocket.MissionChanged{Metadata: meta(channel, 4), NewMission: "SHUTTLE_MIR"},
		rocket.SpeedIncreased{Metadata: meta(channel, 5), By: 700},
		rocket.Exploded{Metadata: meta(channel, 6), Reason: "PRESSURE_VESSEL_FAILURE"},
		rocket.SpeedIncreased{Metadata: meta(channel, 7), By: 100},
	}
}

func TestUpdateConcurrentSerializes(t *testing.T) {
	s := newTestStore(t)
	channel := rocket.Channel("193270a9-c9cf-404a-8f83-838e71d9ae67")
	record(t, s, launched(channel, 1, "Falcon-9", 500, "ARTEMIS"))

	var wg sync.WaitGroup
	errs := make(chan error, 50)
	for n := rocket.MessageNumber(2); n <= 51; n++ {
		wg.Go(func() {
			err := s.Update(t.Context(), channel, func(r *rocket.Rocket) (rocket.Result, error) {
				return r.Record(rocket.SpeedIncreased{Metadata: meta(channel, n), By: 1})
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

	got := get(t, s, channel)
	assert.Equal(t, rocket.Speed(550), got.Speed)
	assert.Equal(t, rocket.MessageNumber(51), got.LastApplied)
	assert.Empty(t, got.Pending)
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
	require.Equal(t, "55P03", pgErr.Code)
	assert.False(t, called, "fn was called without the lock")
	assert.LessOrEqual(t, elapsed, 5*time.Second)
}

func TestUpdateFnErrorLeavesRowUnchanged(t *testing.T) {
	s := newTestStore(t)
	channel := rocket.Channel("c1a2c3d4-0000-4000-8000-000000000002")
	record(t, s, launched(channel, 1, "Falcon-9", 500, "ARTEMIS"))
	before := get(t, s, channel)

	failure := errors.New("boom")
	err := s.Update(t.Context(), channel, func(r *rocket.Rocket) (rocket.Result, error) {
		if _, err := r.Record(rocket.SpeedIncreased{Metadata: meta(channel, 2), By: 1000}); err != nil {
			return rocket.Result{}, err
		}
		return rocket.Result{}, failure
	})
	require.ErrorIs(t, err, failure)

	assertSnapshot(t, before, get(t, s, channel))
}

func TestUpdateShuffledDeliveryMatchesInOrder(t *testing.T) {
	channel := rocket.Channel("d1a2c3d4-0000-4000-8000-000000000003")
	events := flight(channel)

	s := newTestStore(t)
	for _, e := range events {
		record(t, s, e)
	}
	inOrder := get(t, s, channel)
	require.Equal(t, rocket.StatusExploded, inOrder.Status)
	require.Equal(t, rocket.Speed(3000), inOrder.Speed)
	require.Equal(t, rocket.Mission("SHUTTLE_MIR"), inOrder.Mission)
	require.Equal(t, rocket.MessageNumber(7), inOrder.LastApplied)

	reversed := slices.Clone(events)
	slices.Reverse(reversed)
	rng := rand.New(rand.NewPCG(1, 2))
	orders := map[string][]rocket.Event{"reversed": reversed}
	for i := range 5 {
		shuffled := slices.Clone(events)
		rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		orders[string(rune('a'+i))] = shuffled
	}

	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			for _, e := range order {
				record(t, s, e)
			}
			assertSnapshot(t, inOrder, get(t, s, channel))
		})
	}
}

func TestUpdatePendingSurvivesBetweenCalls(t *testing.T) {
	s := newTestStore(t)
	channel := rocket.Channel("e1a2c3d4-0000-4000-8000-000000000004")
	events := flight(channel)

	for _, e := range events[1:] {
		record(t, s, e)
	}

	var pending []rocket.MessageNumber
	err := s.Update(t.Context(), channel, func(r *rocket.Rocket) (rocket.Result, error) {
		snapshot := r.Snapshot()
		assert.Equal(t, rocket.StatusAwaitingLaunch, snapshot.Status)
		assert.Equal(t, rocket.MessageNumber(0), snapshot.LastApplied)
		for _, e := range snapshot.Pending {
			pending = append(pending, e.Meta().Number)
		}
		return rocket.Result{}, nil
	})
	require.NoError(t, err)
	require.Equal(t, []rocket.MessageNumber{2, 3, 4, 5, 6, 7}, pending)

	record(t, s, events[0])
	got := get(t, s, channel)
	assert.Equal(t, rocket.StatusExploded, got.Status)
	assert.Equal(t, rocket.MessageNumber(7), got.LastApplied)
	assert.Empty(t, got.Pending)
}

func TestGetNotFound(t *testing.T) {
	s := newTestStore(t)
	awaiting := rocket.Channel("f1a2c3d4-0000-4000-8000-000000000005")
	record(t, s, rocket.SpeedIncreased{Metadata: meta(awaiting, 2), By: 10})

	tests := map[string]rocket.Channel{
		"unknown":         "f1a2c3d4-0000-4000-8000-000000000099",
		"awaiting launch": awaiting,
	}
	for name, channel := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := s.Get(t.Context(), channel)
			require.ErrorIs(t, err, usecase.ErrNotFound)
		})
	}
}

func TestListSorting(t *testing.T) {
	s := newTestStore(t)
	type seed struct {
		channel  rocket.Channel
		launch   time.Duration
		typ      string
		speed    rocket.Speed
		mission  string
		exploded bool
	}
	seeds := []seed{
		{"3c000000-0000-4000-8000-000000000000", 4 * time.Hour, "Soyuz", 900, "Columbia", false},
		{"1a000000-0000-4000-8000-000000000000", 2 * time.Hour, "Vega", 100, "Apollo", true},
		{"4d000000-0000-4000-8000-000000000000", time.Hour, "Ariane", 400, "Dragon", true},
		{"2b000000-0000-4000-8000-000000000000", 3 * time.Hour, "Falcon", 700, "Bravo", false},
	}
	for _, sd := range seeds {
		record(t, s, rocket.Launched{
			Metadata:    rocket.Metadata{Channel: sd.channel, Number: 1, Time: baseTime.Add(sd.launch)},
			Type:        rocket.RocketType(sd.typ),
			LaunchSpeed: sd.speed,
			Mission:     rocket.Mission(sd.mission),
		})
		if sd.exploded {
			record(t, s, rocket.Exploded{
				Metadata: rocket.Metadata{Channel: sd.channel, Number: 2, Time: baseTime.Add(sd.launch + time.Minute)},
				Reason:   "BOOM",
			})
		}
	}
	record(t, s, rocket.SpeedIncreased{Metadata: meta("00000000-0000-4000-8000-000000000000", 2), By: 1})

	all := make([]rocket.Snapshot, 0, len(seeds))
	for _, sd := range seeds {
		all = append(all, get(t, s, sd.channel))
	}

	keys := map[usecase.SortField]func(a, b rocket.Snapshot) int{
		usecase.SortByChannel:    func(a, b rocket.Snapshot) int { return cmp.Compare(a.Channel, b.Channel) },
		usecase.SortByType:       func(a, b rocket.Snapshot) int { return cmp.Compare(a.Type, b.Type) },
		usecase.SortBySpeed:      func(a, b rocket.Snapshot) int { return cmp.Compare(a.Speed, b.Speed) },
		usecase.SortByMission:    func(a, b rocket.Snapshot) int { return cmp.Compare(a.Mission, b.Mission) },
		usecase.SortByStatus:     func(a, b rocket.Snapshot) int { return cmp.Compare(a.Status, b.Status) },
		usecase.SortByLaunchedAt: func(a, b rocket.Snapshot) int { return a.LaunchedAt.Compare(b.LaunchedAt) },
	}
	require.Len(t, keys, len(usecase.SortFields), "test must cover every sort field")

	for _, field := range usecase.SortFields {
		for _, order := range []usecase.SortOrder{usecase.Ascending, usecase.Descending} {
			t.Run(string(field)+"_"+string(order), func(t *testing.T) {
				want := slices.Clone(all)
				slices.SortFunc(want, func(a, b rocket.Snapshot) int {
					c := keys[field](a, b)
					if order == usecase.Descending {
						c = -c
					}
					return cmp.Or(c, cmp.Compare(a.Channel, b.Channel))
				})

				got, err := s.List(t.Context(), usecase.ListOptions{Sort: field, Order: order})
				require.NoError(t, err)
				assert.Equal(t, channels(want), channels(got))
			})
		}
	}
}

func channels(snapshots []rocket.Snapshot) []rocket.Channel {
	out := make([]rocket.Channel, 0, len(snapshots))
	for _, s := range snapshots {
		out = append(out, s.Channel)
	}
	return out
}

func TestMessagesRecordEveryMessageOnceWithItsState(t *testing.T) {
	s := newTestStore(t)
	channel := rocket.Channel("a2a2c3d4-0000-4000-8000-000000000010")
	events := flight(channel)

	record(t, s, events[2])
	record(t, s, events[1])
	record(t, s, events[1])

	pending := messages(t, s, channel)
	require.Equal(t, []string{"2 pending", "3 pending"}, states(pending))
	for _, m := range pending {
		assert.NotZerof(t, m.ReceivedAt, "pending message %d: receivedAt", m.Event.Meta().Number)
		assert.Zerof(t, m.ProcessedAt, "pending message %d: processedAt", m.Event.Meta().Number)
	}

	for _, e := range append(events[3:], events[0], events[0]) {
		record(t, s, e)
	}

	all := messages(t, s, channel)
	want := []string{"1 applied", "2 applied", "3 applied", "4 applied", "5 applied", "6 applied", "7 ignored"}
	require.Equal(t, want, states(all))
	for i, m := range all {
		assertEvent(t, events[i], m.Event)
		assert.NotZerof(t, m.ProcessedAt, "message %d: processedAt", i+1)
		assert.Falsef(t, m.ProcessedAt.Before(m.ReceivedAt), "message %d: processedAt before receivedAt", i+1)
	}
}

func TestReplayingMessagesRebuildsRocket(t *testing.T) {
	s := newTestStore(t)
	channel := rocket.Channel("b2a2c3d4-0000-4000-8000-000000000011")
	events := flight(channel)
	delivery := append(slices.Clone(events), events[3], events[5])
	rand.New(rand.NewPCG(11, 17)).Shuffle(len(delivery), func(i, j int) {
		delivery[i], delivery[j] = delivery[j], delivery[i]
	})
	for _, e := range delivery {
		record(t, s, e)
	}

	replayed := rocket.New(channel)
	for _, m := range messages(t, s, channel) {
		_, err := replayed.Record(m.Event)
		require.NoErrorf(t, err, "replay message %d", m.Event.Meta().Number)
	}

	got, want := replayed.Snapshot(), get(t, s, channel)
	got.Pending, want.Pending = nil, nil
	assertSnapshot(t, want, got)
}

func states(records []usecase.MessageRecord) []string {
	out := make([]string, 0, len(records))
	for _, r := range records {
		out = append(out, fmt.Sprintf("%d %s", r.Event.Meta().Number, r.State))
	}
	return out
}

func messages(t *testing.T, s *Store, channel rocket.Channel) []usecase.MessageRecord {
	t.Helper()
	page, err := s.Messages(t.Context(), channel, usecase.Page{Number: 1, Size: usecase.MaxPageSize})
	require.NoError(t, err)
	require.LessOrEqual(t, page.TotalRecords, int64(usecase.MaxPageSize), "messages must fit on one page")
	return page.Records
}

func TestMessagesPagination(t *testing.T) {
	s := newTestStore(t)
	channel := rocket.Channel("c2a2c3d4-0000-4000-8000-000000000012")
	record(t, s, launched(channel, 1, "Falcon-9", 500, "ARTEMIS"))
	for n := rocket.MessageNumber(2); n <= 23; n++ {
		record(t, s, rocket.SpeedIncreased{Metadata: meta(channel, n), By: 1})
	}

	tests := []struct {
		page        usecase.Page
		wantNumbers []rocket.MessageNumber
	}{
		{usecase.Page{Number: 1, Size: 10}, []rocket.MessageNumber{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}},
		{usecase.Page{Number: 3, Size: 10}, []rocket.MessageNumber{21, 22, 23}},
		{usecase.Page{Number: 4, Size: 10}, []rocket.MessageNumber{}},
		{usecase.Page{Number: 2, Size: 7}, []rocket.MessageNumber{8, 9, 10, 11, 12, 13, 14}},
	}
	for _, tt := range tests {
		got, err := s.Messages(t.Context(), channel, tt.page)
		require.NoErrorf(t, err, "page %+v", tt.page)
		numbers := []rocket.MessageNumber{}
		for _, r := range got.Records {
			numbers = append(numbers, r.Event.Meta().Number)
		}
		assert.Equalf(t, tt.wantNumbers, numbers, "page %+v numbers", tt.page)
		assert.Equalf(t, int64(23), got.TotalRecords, "page %+v total", tt.page)
		assert.Equalf(t, tt.page.Number, got.Page.Number, "page %+v number", tt.page)
		assert.Equalf(t, tt.page.Size, got.Page.Size, "page %+v size", tt.page)
	}
}

func TestPing(t *testing.T) {
	require.NoError(t, newTestStore(t).Ping(t.Context()))

	pool, err := pgxpool.New(t.Context(), testPool.Config().ConnString())
	require.NoError(t, err)
	pool.Close()
	require.Error(t, NewStore(pool).Ping(t.Context()))
}
