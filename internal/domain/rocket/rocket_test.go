package rocket

import (
	"errors"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"time"
)

const (
	channelA = Channel("193270a9-c9cf-404a-8f83-838e71d9ae67")
	channelB = Channel("467cbde6-01a1-5883-b6df-9bb52c2a468d")
)

var baseTime = time.Date(2026, 12, 13, 6, 42, 0, 0, time.UTC)

func TestRecordProducesSameStateInAnyOrder(t *testing.T) {
	inOrder := New(channelA)
	recordAll(t, inOrder, flight())
	want := inOrder.Snapshot()

	if want.Status != StatusExploded || want.Speed != 2100 || want.Mission != "SHUTTLE_MIR" {
		t.Fatalf("unexpected in-order state: %+v", want)
	}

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
			assertSnapshot(t, r.Snapshot(), want)
		})
	}
}

func TestRecordIgnoresDuplicates(t *testing.T) {
	r := New(channelA)
	for _, e := range flight()[:4] {
		first, err := r.Record(e)
		if err != nil {
			t.Fatal(err)
		}
		if first.Outcome != OutcomeApplied {
			t.Fatalf("message %d: outcome %s, want applied", e.Meta().Number, first.Outcome)
		}
		before := r.Snapshot()

		again, err := r.Record(e)
		if err != nil {
			t.Fatal(err)
		}
		if again.Outcome != OutcomeDuplicate || len(again.Applied) != 0 {
			t.Fatalf("message %d redelivered: %+v, want duplicate", e.Meta().Number, again)
		}
		assertSnapshot(t, r.Snapshot(), before)
	}
}

func TestRecordIgnoresDuplicateOfPendingMessage(t *testing.T) {
	r := New(channelA)
	e := increased(channelA, 3, 10)

	first, _ := r.Record(e)
	second, _ := r.Record(e)

	if first.Outcome != OutcomeBuffered {
		t.Fatalf("first outcome %s, want buffered", first.Outcome)
	}
	if second.Outcome != OutcomeDuplicate {
		t.Fatalf("second outcome %s, want duplicate", second.Outcome)
	}
	if got := len(r.Snapshot().Pending); got != 1 {
		t.Fatalf("pending = %d, want 1", got)
	}
}

func TestRecordBuffersUntilGapIsFilled(t *testing.T) {
	r := New(channelA)
	recordAll(t, r, []Event{launched(channelA, 1, 100)})

	for _, e := range []Event{increased(channelA, 3, 10), increased(channelA, 4, 20), increased(channelA, 5, 30)} {
		res, err := r.Record(e)
		if err != nil {
			t.Fatal(err)
		}
		if res.Outcome != OutcomeBuffered {
			t.Fatalf("message %d: outcome %s, want buffered", e.Meta().Number, res.Outcome)
		}
	}
	if s := r.Snapshot(); s.Speed != 100 || s.LastApplied != 1 || len(s.Pending) != 3 {
		t.Fatalf("state before gap filled: %+v", s)
	}

	res, err := r.Record(increased(channelA, 2, 1))
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != OutcomeApplied || len(res.Applied) != 4 {
		t.Fatalf("gap fill result: outcome %s, applied %d; want applied, 4", res.Outcome, len(res.Applied))
	}
	for i, e := range res.Applied {
		if want := MessageNumber(i + 2); e.Meta().Number != want {
			t.Fatalf("applied[%d] = message %d, want %d", i, e.Meta().Number, want)
		}
	}
	if s := r.Snapshot(); s.Speed != 161 || s.LastApplied != 5 || len(s.Pending) != 0 {
		t.Fatalf("state after gap filled: %+v", s)
	}
}

func TestSpeedChangeBeforeLaunchIsHeldThenApplied(t *testing.T) {
	r := New(channelA)

	res, err := r.Record(increased(channelA, 2, 250))
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != OutcomeBuffered || r.Status() != StatusAwaitingLaunch {
		t.Fatalf("before launch: outcome %s, status %s", res.Outcome, r.Status())
	}
	if r.Status().Visible() {
		t.Fatal("rocket awaiting launch must not be visible")
	}

	recordAll(t, r, []Event{launched(channelA, 1, 500)})

	if s := r.Snapshot(); s.Status != StatusInFlight || s.Speed != 750 || len(s.Pending) != 0 {
		t.Fatalf("after launch: %+v", s)
	}
}

func TestTransitions(t *testing.T) {
	type setup func() *Rocket

	awaiting := func() *Rocket { return New(channelA) }
	inFlight := func() *Rocket {
		r := New(channelA)
		_, _ = r.Record(launched(channelA, 1, 1000))
		return r
	}
	blownUp := func() *Rocket {
		r := inFlight()
		_, _ = r.Record(exploded(channelA, 2))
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
			expect(t, s.Status == StatusInFlight && s.Speed == 7 && s.Type == "Falcon-9" && s.Mission == "ARTEMIS" && !s.LaunchedAt.IsZero(), s)
		}},
		{"awaiting", awaiting, KindSpeedIncreased, false, nil},
		{"awaiting", awaiting, KindSpeedDecreased, false, nil},
		{"awaiting", awaiting, KindMissionChanged, false, nil},
		{"awaiting", awaiting, KindExploded, false, nil},

		{"in flight", inFlight, KindLaunched, false, nil},
		{"in flight", inFlight, KindSpeedIncreased, true, func(t *testing.T, s Snapshot) {
			expect(t, s.Status == StatusInFlight && s.Speed == 1100, s)
		}},
		{"in flight", inFlight, KindSpeedDecreased, true, func(t *testing.T, s Snapshot) {
			expect(t, s.Status == StatusInFlight && s.Speed == 900, s)
		}},
		{"in flight", inFlight, KindMissionChanged, true, func(t *testing.T, s Snapshot) {
			expect(t, s.Status == StatusInFlight && s.Mission == "GEMINI", s)
		}},
		{"in flight", inFlight, KindExploded, true, func(t *testing.T, s Snapshot) {
			expect(t, s.Status == StatusExploded && s.ExplosionReason == "PRESSURE_VESSEL_FAILURE" && s.Speed == 1000 && s.Mission == "ARTEMIS", s)
		}},

		{"exploded", blownUp, KindLaunched, false, nil},
		{"exploded", blownUp, KindSpeedIncreased, false, nil},
		{"exploded", blownUp, KindSpeedDecreased, false, nil},
		{"exploded", blownUp, KindMissionChanged, false, nil},
		{"exploded", blownUp, KindExploded, false, nil},
	}

	for _, tt := range tests {
		t.Run(tt.from+"/"+string(tt.kind), func(t *testing.T) {
			r := tt.setup()
			before := r.Snapshot()
			n := before.LastApplied + 1
			if tt.from == "awaiting" && tt.kind != KindLaunched {
				n = 1
			}

			res, err := r.Record(events[tt.kind](n))
			if err != nil {
				t.Fatal(err)
			}
			after := r.Snapshot()

			if after.LastApplied != n {
				t.Fatalf("lastApplied = %d, want %d", after.LastApplied, n)
			}
			if !tt.allowed {
				if res.Outcome != OutcomeIgnored || len(res.Ignored) != 1 || res.Ignored[0].Status != before.Status {
					t.Fatalf("result %+v, want one ignored event from %s", res, before.Status)
				}
				before.LastApplied = n
				before.UpdatedAt = after.UpdatedAt
				assertSnapshot(t, after, before)
				return
			}
			if res.Outcome != OutcomeApplied || len(res.Ignored) != 0 {
				t.Fatalf("result %+v, want applied", res)
			}
			tt.want(t, after)
		})
	}
}

func TestEventsAfterExplosionAreIgnoredAndStreamKeepsFlowing(t *testing.T) {
	r := New(channelA)
	recordAll(t, r, []Event{launched(channelA, 1, 500), exploded(channelA, 2)})

	res, err := r.Record(increased(channelA, 4, 100))
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != OutcomeBuffered {
		t.Fatalf("outcome %s, want buffered", res.Outcome)
	}

	res, err = r.Record(missionChanged(channelA, 3, "APOLLO"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Ignored) != 2 || len(res.Applied) != 0 {
		t.Fatalf("result %+v, want 2 ignored", res)
	}
	if s := r.Snapshot(); s.LastApplied != 4 || s.Speed != 500 || s.Mission != "ARTEMIS" || s.Status != StatusExploded {
		t.Fatalf("state %+v", s)
	}
}

func TestSpeedNeverGoesBelowZero(t *testing.T) {
	r := New(channelA)
	recordAll(t, r, []Event{launched(channelA, 1, 100), decreased(channelA, 2, 5000)})

	if got := r.Snapshot().Speed; got != 0 {
		t.Fatalf("speed = %d, want 0", got)
	}
}

func TestSpeedIncreaseSaturates(t *testing.T) {
	if got := Speed(math.MaxInt64 - 1).Increase(10); got != math.MaxInt64 {
		t.Fatalf("speed = %d, want MaxInt64", got)
	}
}

func TestRecordRejectsEventForAnotherRocket(t *testing.T) {
	r := New(channelA)

	_, err := r.Record(launched(channelB, 1, 100))

	if !errors.Is(err, ErrChannelMismatch) {
		t.Fatalf("err = %v, want ErrChannelMismatch", err)
	}
	if s := r.Snapshot(); s.LastApplied != 0 || len(s.Pending) != 0 {
		t.Fatalf("state changed: %+v", s)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	r := New(channelA)
	recordAll(t, r, []Event{launched(channelA, 1, 500), increased(channelA, 2, 10), decreased(channelA, 5, 3), increased(channelA, 4, 7)})
	snap := r.Snapshot()

	restored, err := Restore(snap)
	if err != nil {
		t.Fatal(err)
	}
	assertSnapshot(t, restored.Snapshot(), snap)

	if _, err := restored.Record(increased(channelA, 3, 1)); err != nil {
		t.Fatal(err)
	}
	if s := restored.Snapshot(); s.LastApplied != 5 || s.Speed != 515 {
		t.Fatalf("restored rocket did not drain pending: %+v", s)
	}
}

func TestRestoreRejectsInvalidSnapshots(t *testing.T) {
	valid := func() Snapshot {
		r := New(channelA)
		_, _ = r.Record(launched(channelA, 1, 500))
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
			s := valid()
			mutate(&s)
			if _, err := Restore(s); !errors.Is(err, ErrInvalidSnapshot) {
				t.Fatalf("err = %v, want ErrInvalidSnapshot", err)
			}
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
		if err != nil || got != channelA {
			t.Errorf("NewChannel(%q) = %q, %v; want %q", in, got, err, channelA)
		}
	}

	for _, bad := range []string{"", "not-a-uuid", "193270a9-c9cf-404a-8f83-838e71d9ae6z", "193270a9-c9cf-404a-8f83"} {
		if _, err := NewChannel(bad); !errors.Is(err, ErrInvalidChannel) {
			t.Errorf("NewChannel(%q) err = %v, want ErrInvalidChannel", bad, err)
		}
	}
}

func TestValueConstructorsRejectInvalidInput(t *testing.T) {
	if _, err := NewMessageNumber(0); !errors.Is(err, ErrInvalidMessageNumber) {
		t.Errorf("message number 0: %v", err)
	}
	if _, err := NewSpeed(-1); !errors.Is(err, ErrInvalidSpeed) {
		t.Errorf("speed -1: %v", err)
	}
	if _, err := NewRocketType(" "); !errors.Is(err, ErrInvalidRocketType) {
		t.Errorf("blank type: %v", err)
	}
	if _, err := NewMission(""); !errors.Is(err, ErrInvalidMission) {
		t.Errorf("blank mission: %v", err)
	}
	if _, err := NewExplosionReason(""); !errors.Is(err, ErrInvalidExplosionReason) {
		t.Errorf("blank reason: %v", err)
	}
	if _, err := NewMetadata(channelA, 1, time.Time{}); !errors.Is(err, ErrInvalidMessageTime) {
		t.Errorf("zero time: %v", err)
	}
	if _, err := ParseStatus("LANDED"); !errors.Is(err, ErrInvalidStatus) {
		t.Errorf("unknown status: %v", err)
	}
}

func expect(t *testing.T, ok bool, s Snapshot) {
	t.Helper()
	if !ok {
		t.Fatalf("unexpected state: %+v", s)
	}
}

func assertSnapshot(t *testing.T, got, want Snapshot) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot mismatch\n got: %+v\nwant: %+v", got, want)
	}
}
