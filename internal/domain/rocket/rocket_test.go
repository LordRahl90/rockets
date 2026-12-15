package rocket

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	channelA = Channel("193270a9-c9cf-404a-8f83-838e71d9ae67")
	channelB = Channel("467cbde6-01a1-5883-b6df-9bb52c2a468d")
)

var baseTime = time.Date(2026, 12, 13, 6, 42, 0, 0, time.UTC)

func TestRecordProducesSameStateInAnyOrder(t *testing.T) {
	inOrder := New(channelA)
	recordAll(t, inOrder, flight())
	reference := inOrder.Snapshot()

	require.Equal(t, StatusExploded, reference.Status)
	require.Equal(t, Speed(2100), reference.Speed)
	require.Equal(t, Mission("SHUTTLE_MIR"), reference.Mission)

	reversed := flight()
	slices.Reverse(reversed)

	orders := map[string][]Event{"reversed": reversed}
	for seed := range uint64(20) {
		events := flight()
		rand.New(rand.NewPCG(seed, seed)).Shuffle(len(events), func(i, j int) {
			events[i], events[j] = events[j], events[i]
		})
		orders["shuffled"+string(rune('a'+seed))] = events
	}

	for name, events := range orders {
		t.Run(name, func(t *testing.T) {
			r := New(channelA)
			recordAll(t, r, events)
			assertSnapshot(t, r.Snapshot(), reference)
		})
	}
}

func TestRecordIgnoresDuplicates(t *testing.T) {
	r := New(channelA)
	for _, e := range flight()[:4] {
		first, err := r.Record(e)
		require.NoError(t, err, "message %d", e.Meta().Number)
		assert.Equal(t, OutcomeApplied, first.Outcome, "message %d", e.Meta().Number)
		before := r.Snapshot()

		again, err := r.Record(e)
		require.NoError(t, err, "message %d redelivered", e.Meta().Number)
		assert.Equal(t, OutcomeDuplicate, again.Outcome, "message %d redelivered", e.Meta().Number)
		assert.Empty(t, again.Applied, "message %d redelivered", e.Meta().Number)
		assertSnapshot(t, r.Snapshot(), before)
	}
}

func TestRecordIgnoresDuplicateOfPendingMessage(t *testing.T) {
	r := New(channelA)
	e := increased(channelA, 3, 10)

	first, err := r.Record(e)
	require.NoError(t, err)
	second, err := r.Record(e)
	require.NoError(t, err)

	assert.Equal(t, OutcomeBuffered, first.Outcome)
	assert.Equal(t, OutcomeDuplicate, second.Outcome)
	assert.Len(t, r.Snapshot().Pending, 1)
}

func TestRecordBuffersUntilGapIsFilled(t *testing.T) {
	r := New(channelA)
	recordAll(t, r, []Event{launched(channelA, 1, 100)})

	for _, e := range []Event{increased(channelA, 3, 10), increased(channelA, 4, 20), increased(channelA, 5, 30)} {
		res, err := r.Record(e)
		require.NoError(t, err, "message %d", e.Meta().Number)
		assert.Equal(t, OutcomeBuffered, res.Outcome, "message %d", e.Meta().Number)
	}
	before := r.Snapshot()
	assert.Equal(t, Speed(100), before.Speed)
	assert.Equal(t, MessageNumber(1), before.LastApplied)
	assert.Len(t, before.Pending, 3)

	res, err := r.Record(increased(channelA, 2, 1))
	require.NoError(t, err)
	assert.Equal(t, OutcomeApplied, res.Outcome)
	require.Len(t, res.Applied, 4)
	for i, e := range res.Applied {
		assert.Equal(t, MessageNumber(i+2), e.Meta().Number, "applied[%d]", i)
	}
	after := r.Snapshot()
	assert.Equal(t, Speed(161), after.Speed)
	assert.Equal(t, MessageNumber(5), after.LastApplied)
	assert.Empty(t, after.Pending)
}

func TestSpeedChangeBeforeLaunchIsHeldThenApplied(t *testing.T) {
	r := New(channelA)

	res, err := r.Record(increased(channelA, 2, 250))
	require.NoError(t, err)
	assert.Equal(t, OutcomeBuffered, res.Outcome)
	assert.Equal(t, StatusAwaitingLaunch, r.Status())
	assert.False(t, r.Status().Visible(), "rocket awaiting launch must not be visible")

	recordAll(t, r, []Event{launched(channelA, 1, 500)})

	s := r.Snapshot()
	assert.Equal(t, StatusInFlight, s.Status)
	assert.Equal(t, Speed(750), s.Speed)
	assert.Empty(t, s.Pending)
}

func TestTransitions(t *testing.T) {
	type setup func(t *testing.T) *Rocket

	awaiting := func(*testing.T) *Rocket { return New(channelA) }
	inFlight := func(t *testing.T) *Rocket {
		r := New(channelA)
		recordAll(t, r, []Event{launched(channelA, 1, 1000)})
		return r
	}
	blownUp := func(t *testing.T) *Rocket {
		r := inFlight(t)
		recordAll(t, r, []Event{exploded(channelA, 2)})
		return r
	}

	events := map[Kind]func(n MessageNumber) Event{
		KindLaunched:       func(n MessageNumber) Event { return launched(channelA, n, 7) },
		KindSpeedIncreased: func(n MessageNumber) Event { return increased(channelA, n, 100) },
		KindSpeedDecreased: func(n MessageNumber) Event { return decreased(channelA, n, 100) },
		KindMissionChanged: func(n MessageNumber) Event { return missionChanged(channelA, n, "GEMINI") },
		KindExploded:       func(n MessageNumber) Event { return exploded(channelA, n) },
	}

	tests := []struct {
		from    string
		setup   setup
		kind    Kind
		allowed bool
		want    func(t *testing.T, s Snapshot)
	}{
		{"awaiting", awaiting, KindLaunched, true, func(t *testing.T, s Snapshot) {
			assert.Equal(t, StatusInFlight, s.Status)
			assert.Equal(t, Speed(7), s.Speed)
			assert.Equal(t, RocketType("Falcon-9"), s.Type)
			assert.Equal(t, Mission("ARTEMIS"), s.Mission)
			assert.NotZero(t, s.LaunchedAt, "launchedAt must be set")
		}},
		{"awaiting", awaiting, KindSpeedIncreased, false, nil},
		{"awaiting", awaiting, KindSpeedDecreased, false, nil},
		{"awaiting", awaiting, KindMissionChanged, false, nil},
		{"awaiting", awaiting, KindExploded, false, nil},

		{"in flight", inFlight, KindLaunched, false, nil},
		{"in flight", inFlight, KindSpeedIncreased, true, func(t *testing.T, s Snapshot) {
			assert.Equal(t, StatusInFlight, s.Status)
			assert.Equal(t, Speed(1100), s.Speed)
		}},
		{"in flight", inFlight, KindSpeedDecreased, true, func(t *testing.T, s Snapshot) {
			assert.Equal(t, StatusInFlight, s.Status)
			assert.Equal(t, Speed(900), s.Speed)
		}},
		{"in flight", inFlight, KindMissionChanged, true, func(t *testing.T, s Snapshot) {
			assert.Equal(t, StatusInFlight, s.Status)
			assert.Equal(t, Mission("GEMINI"), s.Mission)
		}},
		{"in flight", inFlight, KindExploded, true, func(t *testing.T, s Snapshot) {
			assert.Equal(t, StatusExploded, s.Status)
			assert.Equal(t, ExplosionReason("PRESSURE_VESSEL_FAILURE"), s.ExplosionReason)
			assert.Equal(t, Speed(1000), s.Speed)
			assert.Equal(t, Mission("ARTEMIS"), s.Mission)
		}},

		{"exploded", blownUp, KindLaunched, false, nil},
		{"exploded", blownUp, KindSpeedIncreased, false, nil},
		{"exploded", blownUp, KindSpeedDecreased, false, nil},
		{"exploded", blownUp, KindMissionChanged, false, nil},
		{"exploded", blownUp, KindExploded, false, nil},
	}

	for _, tt := range tests {
		t.Run(tt.from+"/"+string(tt.kind), func(t *testing.T) {
			r := tt.setup(t)
			before := r.Snapshot()
			n := before.LastApplied + 1
			if tt.from == "awaiting" && tt.kind != KindLaunched {
				n = 1
			}

			res, err := r.Record(events[tt.kind](n))
			require.NoError(t, err)
			after := r.Snapshot()

			require.Equal(t, n, after.LastApplied)
			if !tt.allowed {
				assert.Equal(t, OutcomeIgnored, res.Outcome)
				require.Len(t, res.Ignored, 1)
				assert.Equal(t, before.Status, res.Ignored[0].Status)
				before.LastApplied = n
				before.UpdatedAt = after.UpdatedAt
				assertSnapshot(t, after, before)
				return
			}
			assert.Equal(t, OutcomeApplied, res.Outcome)
			assert.Empty(t, res.Ignored)
			tt.want(t, after)
		})
	}
}

func TestEventsAfterExplosionAreIgnoredAndStreamKeepsFlowing(t *testing.T) {
	r := New(channelA)
	recordAll(t, r, []Event{launched(channelA, 1, 500), exploded(channelA, 2)})

	res, err := r.Record(increased(channelA, 4, 100))
	require.NoError(t, err)
	assert.Equal(t, OutcomeBuffered, res.Outcome)

	res, err = r.Record(missionChanged(channelA, 3, "APOLLO"))
	require.NoError(t, err)
	assert.Len(t, res.Ignored, 2)
	assert.Empty(t, res.Applied)

	s := r.Snapshot()
	assert.Equal(t, MessageNumber(4), s.LastApplied)
	assert.Equal(t, Speed(500), s.Speed)
	assert.Equal(t, Mission("ARTEMIS"), s.Mission)
	assert.Equal(t, StatusExploded, s.Status)
}

func TestSpeedNeverGoesBelowZero(t *testing.T) {
	r := New(channelA)
	recordAll(t, r, []Event{launched(channelA, 1, 100), decreased(channelA, 2, 5000)})

	assert.Equal(t, Speed(0), r.Snapshot().Speed)
}

func TestSpeedIncreaseSaturates(t *testing.T) {
	assert.Equal(t, Speed(math.MaxInt64), Speed(math.MaxInt64-1).Increase(10))
}

func TestRecordRejectsEventForAnotherRocket(t *testing.T) {
	r := New(channelA)

	_, err := r.Record(launched(channelB, 1, 100))

	require.ErrorIs(t, err, ErrChannelMismatch)
	s := r.Snapshot()
	assert.Equal(t, MessageNumber(0), s.LastApplied)
	assert.Empty(t, s.Pending)
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	r := New(channelA)
	recordAll(t, r, []Event{
		launched(channelA, 1, 500),
		increased(channelA, 2, 10),
		decreased(channelA, 5, 3),
		increased(channelA, 4, 7),
	})
	snap := r.Snapshot()

	restored, err := Restore(snap)
	require.NoError(t, err)
	assertSnapshot(t, restored.Snapshot(), snap)

	_, err = restored.Record(increased(channelA, 3, 1))
	require.NoError(t, err)
	s := restored.Snapshot()
	assert.Equal(t, MessageNumber(5), s.LastApplied)
	assert.Equal(t, Speed(515), s.Speed)
}

func TestRestoreRejectsInvalidSnapshots(t *testing.T) {
	valid := func(t *testing.T) Snapshot {
		t.Helper()
		r := New(channelA)
		recordAll(t, r, []Event{launched(channelA, 1, 500)})
		return r.Snapshot()
	}

	tests := map[string]func(s *Snapshot){
		"unknown status":         func(s *Snapshot) { s.Status = "ORBITING" },
		"bad channel":            func(s *Snapshot) { s.Channel = "not-a-uuid" },
		"negative speed":         func(s *Snapshot) { s.Speed = -1 },
		"launched without type":  func(s *Snapshot) { s.Type = "" },
		"exploded without cause": func(s *Snapshot) { s.Status = StatusExploded },
		"stale pending":          func(s *Snapshot) { s.Pending = []Event{increased(channelA, 1, 1)} },
		"foreign pending":        func(s *Snapshot) { s.Pending = []Event{increased(channelB, 3, 1)} },
		"repeated pending": func(s *Snapshot) {
			s.Pending = []Event{increased(channelA, 3, 1), decreased(channelA, 3, 1)}
		},
	}

	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			s := valid(t)
			mutate(&s)
			_, err := Restore(s)
			require.ErrorIs(t, err, ErrInvalidSnapshot)
		})
	}
}

func TestNewChannel(t *testing.T) {
	for _, in := range []string{
		" 193270A9-C9CF-404A-8F83-838E71D9AE67 ",
		"193270a9c9cf404a8f83838e71d9ae67",
		"urn:uuid:193270a9-c9cf-404a-8f83-838e71d9ae67",
	} {
		got, err := NewChannel(in)
		require.NoError(t, err, "NewChannel(%q)", in)
		assert.Equal(t, channelA, got, "NewChannel(%q)", in)
	}

	for _, bad := range []string{"", "not-a-uuid", "193270a9-c9cf-404a-8f83-838e71d9ae6z", "193270a9-c9cf-404a-8f83"} {
		_, err := NewChannel(bad)
		require.ErrorIs(t, err, ErrInvalidChannel, "NewChannel(%q)", bad)
	}
}

func TestValueConstructorsRejectInvalidInput(t *testing.T) {
	_, err := NewMessageNumber(0)
	require.ErrorIs(t, err, ErrInvalidMessageNumber)

	_, err = NewSpeed(-1)
	require.ErrorIs(t, err, ErrInvalidSpeed)

	_, err = NewRocketType(" ")
	require.ErrorIs(t, err, ErrInvalidRocketType)

	_, err = NewMission("")
	require.ErrorIs(t, err, ErrInvalidMission)

	_, err = NewExplosionReason("")
	require.ErrorIs(t, err, ErrInvalidExplosionReason)

	_, err = NewMetadata(channelA, 1, time.Time{})
	require.ErrorIs(t, err, ErrInvalidMessageTime)

	_, err = ParseStatus("LANDED")
	require.ErrorIs(t, err, ErrInvalidStatus)
}

func assertSnapshot(t *testing.T, got, want Snapshot) {
	t.Helper()
	assert.Equal(t, want.Channel, got.Channel, "channel")
	assert.Equal(t, want.Status, got.Status, "status")
	assert.Equal(t, want.Type, got.Type, "type")
	assert.Equal(t, want.Speed, got.Speed, "speed")
	assert.Equal(t, want.Mission, got.Mission, "mission")
	assert.Equal(t, want.ExplosionReason, got.ExplosionReason, "explosion reason")
	assert.WithinDuration(t, want.LaunchedAt, got.LaunchedAt, 0, "launchedAt")
	assert.WithinDuration(t, want.UpdatedAt, got.UpdatedAt, 0, "updatedAt")
	assert.Equal(t, want.LastApplied, got.LastApplied, "last applied")
	require.Len(t, got.Pending, len(want.Pending), "pending")
	for i := range want.Pending {
		assertSameEvent(t, got.Pending[i], want.Pending[i])
	}
}

func assertSameEvent(t *testing.T, got, want Event) {
	t.Helper()
	gm, wm := got.Meta(), want.Meta()
	require.Equal(t, want.Kind(), got.Kind(), "message %d: kind", wm.Number)
	assert.Equal(t, wm.Channel, gm.Channel, "message %d: channel", wm.Number)
	assert.Equal(t, wm.Number, gm.Number, "message %d: number", wm.Number)
	assert.WithinDuration(t, wm.Time, gm.Time, 0, "message %d: time", wm.Number)

	switch w := want.(type) {
	case Launched:
		g, ok := got.(Launched)
		require.True(t, ok, "message %d: got %T, want %T", wm.Number, got, want)
		assert.Equal(t, w.Type, g.Type, "message %d: type", wm.Number)
		assert.Equal(t, w.LaunchSpeed, g.LaunchSpeed, "message %d: launch speed", wm.Number)
		assert.Equal(t, w.Mission, g.Mission, "message %d: mission", wm.Number)
	case SpeedIncreased:
		g, ok := got.(SpeedIncreased)
		require.True(t, ok, "message %d: got %T, want %T", wm.Number, got, want)
		assert.Equal(t, w.By, g.By, "message %d: by", wm.Number)
	case SpeedDecreased:
		g, ok := got.(SpeedDecreased)
		require.True(t, ok, "message %d: got %T, want %T", wm.Number, got, want)
		assert.Equal(t, w.By, g.By, "message %d: by", wm.Number)
	case MissionChanged:
		g, ok := got.(MissionChanged)
		require.True(t, ok, "message %d: got %T, want %T", wm.Number, got, want)
		assert.Equal(t, w.NewMission, g.NewMission, "message %d: new mission", wm.Number)
	case Exploded:
		g, ok := got.(Exploded)
		require.True(t, ok, "message %d: got %T, want %T", wm.Number, got, want)
		assert.Equal(t, w.Reason, g.Reason, "message %d: reason", wm.Number)
	default:
		require.Failf(t, "unexpected event type", "%T", want)
	}
}
