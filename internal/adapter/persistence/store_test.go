package persistence

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"rockets/internal/domain/rocket"
	"rockets/internal/usecase"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var baseTime = time.Date(2026, time.December, 1, 10, 0, 0, 0, time.UTC)

func meta(channel rocket.Channel, number rocket.MessageNumber) rocket.Metadata {
	return rocket.Metadata{Channel: channel, Number: number, Time: baseTime.Add(time.Duration(number) * time.Second)}
}

func launched(channel rocket.Channel, number rocket.MessageNumber, rocketType string, speed rocket.Speed, mission string) rocket.Event {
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
	if err != nil {
		t.Fatalf("record message %d: %v", e.Meta().Number, err)
	}
}

func get(t *testing.T, s *Store, channel rocket.Channel) rocket.Snapshot {
	t.Helper()
	snapshot, err := s.Get(t.Context(), channel)
	if err != nil {
		t.Fatalf("get rocket %s: %v", channel, err)
	}
	return snapshot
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
		t.Errorf("concurrent update: %v", err)
	}

	got := get(t, s, channel)
	if got.Speed != 550 {
		t.Errorf("speed = %d, want 550", got.Speed)
	}
	if got.LastApplied != 51 {
		t.Errorf("lastApplied = %d, want 51", got.LastApplied)
	}
	if len(got.Pending) != 0 {
		t.Errorf("pending = %d events, want none", len(got.Pending))
	}
}

func TestUpdateLockTimeout(t *testing.T) {
	s := newTestStore(t)
	s.lockTimeout = 200 * time.Millisecond
	channel := rocket.Channel("b1a2c3d4-0000-4000-8000-000000000001")
	record(t, s, launched(channel, 1, "Falcon-9", 500, "ARTEMIS"))

	holder, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin holder: %v", err)
	}
	defer func() {
		_ = holder.Rollback(context.Background())
	}()
	if _, err := holder.Exec(t.Context(), "SELECT 1 FROM rockets WHERE channel = $1 FOR UPDATE", channel.String()); err != nil {
		t.Fatalf("hold lock: %v", err)
	}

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
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("err = %v, want lock_not_available (55P03)", err)
	}
	if called {
		t.Error("fn was called without the lock")
	}
	if elapsed > 5*time.Second {
		t.Errorf("update took %s, want about the lock timeout", elapsed)
	}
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
	if !errors.Is(err, failure) {
		t.Fatalf("err = %v, want %v", err, failure)
	}

	if after := get(t, s, channel); !reflect.DeepEqual(after, before) {
		t.Errorf("rocket changed after failed update:\nbefore %+v\nafter  %+v", before, after)
	}
}

func TestUpdateShuffledDeliveryMatchesInOrder(t *testing.T) {
	channel := rocket.Channel("d1a2c3d4-0000-4000-8000-000000000003")
	events := flight(channel)

	s := newTestStore(t)
	for _, e := range events {
		record(t, s, e)
	}
	want := get(t, s, channel)
	if want.Status != rocket.StatusExploded || want.Speed != 3000 || want.Mission != "SHUTTLE_MIR" || want.LastApplied != 7 {
		t.Fatalf("unexpected in-order result: %+v", want)
	}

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
			if got := get(t, s, channel); !reflect.DeepEqual(got, want) {
				t.Errorf("shuffled result differs:\ngot  %+v\nwant %+v", got, want)
			}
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
		if snapshot.Status != rocket.StatusAwaitingLaunch || snapshot.LastApplied != 0 {
			t.Errorf("unexpected state before launch: %+v", snapshot)
		}
		for _, e := range snapshot.Pending {
			pending = append(pending, e.Meta().Number)
		}
		return rocket.Result{}, nil
	})
	if err != nil {
		t.Fatalf("inspect rocket: %v", err)
	}
	if want := []rocket.MessageNumber{2, 3, 4, 5, 6, 7}; !slices.Equal(pending, want) {
		t.Fatalf("pending = %v, want %v", pending, want)
	}

	record(t, s, events[0])
	got := get(t, s, channel)
	if got.Status != rocket.StatusExploded || got.LastApplied != 7 || len(got.Pending) != 0 {
		t.Errorf("unexpected state after launch: %+v", got)
	}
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
			if _, err := s.Get(t.Context(), channel); !errors.Is(err, usecase.ErrNotFound) {
				t.Errorf("err = %v, want %v", err, usecase.ErrNotFound)
			}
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
			record(t, s, rocket.Exploded{Metadata: rocket.Metadata{Channel: sd.channel, Number: 2, Time: baseTime.Add(sd.launch + time.Minute)}, Reason: "BOOM"})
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
	if len(keys) != len(usecase.SortFields) {
		t.Fatalf("test covers %d sort fields, usecase has %d", len(keys), len(usecase.SortFields))
	}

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
				if err != nil {
					t.Fatalf("list: %v", err)
				}
				if !slices.Equal(channels(got), channels(want)) {
					t.Errorf("order = %v, want %v", channels(got), channels(want))
				}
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
	if got := states(pending); !slices.Equal(got, []string{"2 pending", "3 pending"}) {
		t.Fatalf("before launch = %v, want 2 and 3 pending", got)
	}
	for _, m := range pending {
		if m.ReceivedAt.IsZero() || !m.ProcessedAt.IsZero() {
			t.Errorf("pending message %d: receivedAt %v processedAt %v", m.Event.Meta().Number, m.ReceivedAt, m.ProcessedAt)
		}
	}

	for _, e := range append(events[3:], events[0], events[0]) {
		record(t, s, e)
	}

	all := messages(t, s, channel)
	want := []string{"1 applied", "2 applied", "3 applied", "4 applied", "5 applied", "6 applied", "7 ignored"}
	if got := states(all); !slices.Equal(got, want) {
		t.Fatalf("after launch = %v, want %v", got, want)
	}
	for i, m := range all {
		if !reflect.DeepEqual(m.Event, events[i]) {
			t.Errorf("message %d = %+v, want %+v", i+1, m.Event, events[i])
		}
		if m.ProcessedAt.IsZero() || m.ProcessedAt.Before(m.ReceivedAt) {
			t.Errorf("message %d: receivedAt %v processedAt %v", i+1, m.ReceivedAt, m.ProcessedAt)
		}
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
		if _, err := replayed.Record(m.Event); err != nil {
			t.Fatalf("replay message %d: %v", m.Event.Meta().Number, err)
		}
	}

	got, want := replayed.Snapshot(), get(t, s, channel)
	got.Pending, want.Pending = nil, nil
	if !reflect.DeepEqual(got, want) {
		t.Errorf("replayed rocket differs from stored rocket:\nreplayed %+v\nstored   %+v", got, want)
	}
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
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	if page.TotalRecords > usecase.MaxPageSize {
		t.Fatalf("rocket has %d messages, more than one page", page.TotalRecords)
	}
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
		if err != nil {
			t.Fatalf("messages %+v: %v", tt.page, err)
		}
		numbers := []rocket.MessageNumber{}
		for _, r := range got.Records {
			numbers = append(numbers, r.Event.Meta().Number)
		}
		if !slices.Equal(numbers, tt.wantNumbers) || got.TotalRecords != 23 || got.Page != tt.page {
			t.Errorf("page %+v = numbers %v, total %d, page %+v; want %v, 23", tt.page, numbers, got.TotalRecords, got.Page, tt.wantNumbers)
		}
	}
}

func TestPing(t *testing.T) {
	if err := newTestStore(t).Ping(t.Context()); err != nil {
		t.Fatalf("Ping on a reachable database: %v", err)
	}

	pool, err := pgxpool.New(t.Context(), testPool.Config().ConnString())
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	pool.Close()
	if err := NewStore(pool).Ping(t.Context()); err == nil {
		t.Fatal("Ping on a closed pool: want an error, got nil")
	}
}
