package rocket_test

import (
	"errors"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"time"

	"rockets/internal/domain/rocket"
)

const (
	channelA = rocket.Channel("193270a9-c9cf-404a-8f83-838e71d9ae67")
	channelB = rocket.Channel("467cbde6-01a1-5883-b6df-9bb52c2a468d")
)

var baseTime = time.Date(2026, 12, 13, 6, 42, 0, 0, time.UTC)

func meta(ch rocket.Channel, n rocket.MessageNumber) rocket.Metadata {
	return rocket.Metadata{Channel: ch, Number: n, Time: baseTime.Add(time.Duration(n) * time.Second)}
}

func launched(ch rocket.Channel, n rocket.MessageNumber, speed rocket.Speed) rocket.Launched {
	return rocket.Launched{Metadata: meta(ch, n), Type: "Falcon-9", LaunchSpeed: speed, Mission: "ARTEMIS"}
}

func increased(ch rocket.Channel, n rocket.MessageNumber, by rocket.Speed) rocket.SpeedIncreased {
	return rocket.SpeedIncreased{Metadata: meta(ch, n), By: by}
}

func decreased(ch rocket.Channel, n rocket.MessageNumber, by rocket.Speed) rocket.SpeedDecreased {
	return rocket.SpeedDecreased{Metadata: meta(ch, n), By: by}
}

func missionChanged(ch rocket.Channel, n rocket.MessageNumber, m rocket.Mission) rocket.MissionChanged {
	return rocket.MissionChanged{Metadata: meta(ch, n), NewMission: m}
}

func exploded(ch rocket.Channel, n rocket.MessageNumber) rocket.Exploded {
	return rocket.Exploded{Metadata: meta(ch, n), Reason: "PRESSURE_VESSEL_FAILURE"}
}

func flight() []rocket.Event {
	return []rocket.Event{
		launched(channelA, 1, 500),
		increased(channelA, 2, 3000),
		decreased(channelA, 3, 1500),
		missionChanged(channelA, 4, "SHUTTLE_MIR"),
		increased(channelA, 5, 200),
		decreased(channelA, 6, 100),
		exploded(channelA, 7),
	}
}

func recordAll(t *testing.T, r *rocket.Rocket, events []rocket.Event) {
	t.Helper()
	for _, e := range events {
		if _, err := r.Record(e); err != nil {
			t.Fatalf("record %d: %v", e.Meta().Number, err)
		}
	}
}

func TestRecordProducesSameStateInAnyOrder(t *testing.T) {
	inOrder := rocket.New(channelA)
	recordAll(t, inOrder, flight())
	want := inOrder.Snapshot()

	if want.Status != rocket.StatusExploded || want.Speed != 2100 || want.Mission != "SHUTTLE_MIR" {
		t.Fatalf("unexpected in-order state: %+v", want)
	}

	reversed := flight()
	slices.Reverse(reversed)

	orders := map[string][]rocket.Event{"reversed": reversed}
	for seed := range uint64(20) {
		events := flight()
		rand.New(rand.NewPCG(seed, seed)).Shuffle(len(events), func(i, j int) {
			events[i], events[j] = events[j], events[i]
		})
		orders["shuffled"+string(rune('a'+seed))] = events
	}

	for name, events := range orders {
		t.Run(name, func(t *testing.T) {
			r := rocket.New(channelA)
			recordAll(t, r, events)
			assertSnapshot(t, r.Snapshot(), want)
		})
	}
}

func TestRecordIgnoresDuplicates(t *testing.T) {
	r := rocket.New(channelA)
	for _, e := range flight()[:4] {
		first, err := r.Record(e)
		if err != nil {
			t.Fatal(err)
		}
		if first.Outcome != rocket.OutcomeApplied {
			t.Fatalf("message %d: outcome %s, want applied", e.Meta().Number, first.Outcome)
		}
		before := r.Snapshot()

		again, err := r.Record(e)
		if err != nil {
			t.Fatal(err)
		}
		if again.Outcome != rocket.OutcomeDuplicate || len(again.Applied) != 0 {
			t.Fatalf("message %d redelivered: %+v, want duplicate", e.Meta().Number, again)
		}
		assertSnapshot(t, r.Snapshot(), before)
	}
}

func TestRecordIgnoresDuplicateOfPendingMessage(t *testing.T) {
	r := rocket.New(channelA)
	e := increased(channelA, 3, 10)

	first, _ := r.Record(e)
	second, _ := r.Record(e)

	if first.Outcome != rocket.OutcomeBuffered {
		t.Fatalf("first outcome %s, want buffered", first.Outcome)
	}
	if second.Outcome != rocket.OutcomeDuplicate {
		t.Fatalf("second outcome %s, want duplicate", second.Outcome)
	}
	if got := len(r.Snapshot().Pending); got != 1 {
		t.Fatalf("pending = %d, want 1", got)
	}
}

func TestRecordBuffersUntilGapIsFilled(t *testing.T) {
	r := rocket.New(channelA)
	recordAll(t, r, []rocket.Event{launched(channelA, 1, 100)})

	for _, e := range []rocket.Event{increased(channelA, 3, 10), increased(channelA, 4, 20), increased(channelA, 5, 30)} {
		res, err := r.Record(e)
		if err != nil {
			t.Fatal(err)
		}
		if res.Outcome != rocket.OutcomeBuffered {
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
	if res.Outcome != rocket.OutcomeApplied || len(res.Applied) != 4 {
		t.Fatalf("gap fill result: outcome %s, applied %d; want applied, 4", res.Outcome, len(res.Applied))
	}
	for i, e := range res.Applied {
		if want := rocket.MessageNumber(i + 2); e.Meta().Number != want {
			t.Fatalf("applied[%d] = message %d, want %d", i, e.Meta().Number, want)
		}
	}
	if s := r.Snapshot(); s.Speed != 161 || s.LastApplied != 5 || len(s.Pending) != 0 {
		t.Fatalf("state after gap filled: %+v", s)
	}
}

func TestSpeedChangeBeforeLaunchIsHeldThenApplied(t *testing.T) {
	r := rocket.New(channelA)

	res, err := r.Record(increased(channelA, 2, 250))
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != rocket.OutcomeBuffered || r.Status() != rocket.StatusAwaitingLaunch {
		t.Fatalf("before launch: outcome %s, status %s", res.Outcome, r.Status())
	}
	if r.Status().Visible() {
		t.Fatal("rocket awaiting launch must not be visible")
	}

	recordAll(t, r, []rocket.Event{launched(channelA, 1, 500)})

	if s := r.Snapshot(); s.Status != rocket.StatusInFlight || s.Speed != 750 || len(s.Pending) != 0 {
		t.Fatalf("after launch: %+v", s)
	}
}

func TestTransitions(t *testing.T) {
	type setup func() *rocket.Rocket

	awaiting := func() *rocket.Rocket { return rocket.New(channelA) }
	inFlight := func() *rocket.Rocket {
		r := rocket.New(channelA)
		_, _ = r.Record(launched(channelA, 1, 1000))
		return r
	}
	blownUp := func() *rocket.Rocket {
		r := inFlight()
		_, _ = r.Record(exploded(channelA, 2))
		return r
	}

	events := map[rocket.Kind]func(n rocket.MessageNumber) rocket.Event{
		rocket.KindLaunched:       func(n rocket.MessageNumber) rocket.Event { return launched(channelA, n, 7) },
		rocket.KindSpeedIncreased: func(n rocket.MessageNumber) rocket.Event { return increased(channelA, n, 100) },
		rocket.KindSpeedDecreased: func(n rocket.MessageNumber) rocket.Event { return decreased(channelA, n, 100) },
		rocket.KindMissionChanged: func(n rocket.MessageNumber) rocket.Event { return missionChanged(channelA, n, "GEMINI") },
		rocket.KindExploded:       func(n rocket.MessageNumber) rocket.Event { return exploded(channelA, n) },
	}

	tests := []struct {
		from    string
		setup   setup
		kind    rocket.Kind
		allowed bool
		want    func(t *testing.T, s rocket.Snapshot)
	}{
		{"awaiting", awaiting, rocket.KindLaunched, true, func(t *testing.T, s rocket.Snapshot) {
			expect(t, s.Status == rocket.StatusInFlight && s.Speed == 7 && s.Type == "Falcon-9" && s.Mission == "ARTEMIS" && !s.LaunchedAt.IsZero(), s)
		}},
		{"awaiting", awaiting, rocket.KindSpeedIncreased, false, nil},
		{"awaiting", awaiting, rocket.KindSpeedDecreased, false, nil},
		{"awaiting", awaiting, rocket.KindMissionChanged, false, nil},
		{"awaiting", awaiting, rocket.KindExploded, false, nil},

		{"in flight", inFlight, rocket.KindLaunched, false, nil},
		{"in flight", inFlight, rocket.KindSpeedIncreased, true, func(t *testing.T, s rocket.Snapshot) {
			expect(t, s.Status == rocket.StatusInFlight && s.Speed == 1100, s)
		}},
		{"in flight", inFlight, rocket.KindSpeedDecreased, true, func(t *testing.T, s rocket.Snapshot) {
			expect(t, s.Status == rocket.StatusInFlight && s.Speed == 900, s)
		}},
		{"in flight", inFlight, rocket.KindMissionChanged, true, func(t *testing.T, s rocket.Snapshot) {
			expect(t, s.Status == rocket.StatusInFlight && s.Mission == "GEMINI", s)
		}},
		{"in flight", inFlight, rocket.KindExploded, true, func(t *testing.T, s rocket.Snapshot) {
			expect(t, s.Status == rocket.StatusExploded && s.ExplosionReason == "PRESSURE_VESSEL_FAILURE" && s.Speed == 1000 && s.Mission == "ARTEMIS", s)
		}},

		{"exploded", blownUp, rocket.KindLaunched, false, nil},
		{"exploded", blownUp, rocket.KindSpeedIncreased, false, nil},
		{"exploded", blownUp, rocket.KindSpeedDecreased, false, nil},
		{"exploded", blownUp, rocket.KindMissionChanged, false, nil},
		{"exploded", blownUp, rocket.KindExploded, false, nil},
	}

	for _, tt := range tests {
		t.Run(tt.from+"/"+string(tt.kind), func(t *testing.T) {
			r := tt.setup()
			before := r.Snapshot()
			n := before.LastApplied + 1
			if tt.from == "awaiting" && tt.kind != rocket.KindLaunched {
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
				if res.Outcome != rocket.OutcomeIgnored || len(res.Ignored) != 1 || res.Ignored[0].Status != before.Status {
					t.Fatalf("result %+v, want one ignored event from %s", res, before.Status)
				}
				before.LastApplied = n
				before.UpdatedAt = after.UpdatedAt
				assertSnapshot(t, after, before)
				return
			}
			if res.Outcome != rocket.OutcomeApplied || len(res.Ignored) != 0 {
				t.Fatalf("result %+v, want applied", res)
			}
			tt.want(t, after)
		})
	}
}

func TestEventsAfterExplosionAreIgnoredAndStreamKeepsFlowing(t *testing.T) {
	r := rocket.New(channelA)
	recordAll(t, r, []rocket.Event{launched(channelA, 1, 500), exploded(channelA, 2)})

	res, err := r.Record(increased(channelA, 4, 100))
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != rocket.OutcomeBuffered {
		t.Fatalf("outcome %s, want buffered", res.Outcome)
	}

	res, err = r.Record(missionChanged(channelA, 3, "APOLLO"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Ignored) != 2 || len(res.Applied) != 0 {
		t.Fatalf("result %+v, want 2 ignored", res)
	}
	if s := r.Snapshot(); s.LastApplied != 4 || s.Speed != 500 || s.Mission != "ARTEMIS" || s.Status != rocket.StatusExploded {
		t.Fatalf("state %+v", s)
	}
}

func TestSpeedNeverGoesBelowZero(t *testing.T) {
	r := rocket.New(channelA)
	recordAll(t, r, []rocket.Event{launched(channelA, 1, 100), decreased(channelA, 2, 5000)})

	if got := r.Snapshot().Speed; got != 0 {
		t.Fatalf("speed = %d, want 0", got)
	}
}

func TestSpeedIncreaseSaturates(t *testing.T) {
	if got := rocket.Speed(math.MaxInt64 - 1).Increase(10); got != math.MaxInt64 {
		t.Fatalf("speed = %d, want MaxInt64", got)
	}
}

func TestRecordRejectsEventForAnotherRocket(t *testing.T) {
	r := rocket.New(channelA)

	_, err := r.Record(launched(channelB, 1, 100))

	if !errors.Is(err, rocket.ErrChannelMismatch) {
		t.Fatalf("err = %v, want ErrChannelMismatch", err)
	}
	if s := r.Snapshot(); s.LastApplied != 0 || len(s.Pending) != 0 {
		t.Fatalf("state changed: %+v", s)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	r := rocket.New(channelA)
	recordAll(t, r, []rocket.Event{launched(channelA, 1, 500), increased(channelA, 2, 10), decreased(channelA, 5, 3), increased(channelA, 4, 7)})
	snap := r.Snapshot()

	restored, err := rocket.Restore(snap)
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
	valid := func() rocket.Snapshot {
		r := rocket.New(channelA)
		_, _ = r.Record(launched(channelA, 1, 500))
		return r.Snapshot()
	}

	tests := map[string]func(s *rocket.Snapshot){
		"unknown status":         func(s *rocket.Snapshot) { s.Status = "ORBITING" },
		"bad channel":            func(s *rocket.Snapshot) { s.Channel = "not-a-uuid" },
		"negative speed":         func(s *rocket.Snapshot) { s.Speed = -1 },
		"launched without type":  func(s *rocket.Snapshot) { s.Type = "" },
		"exploded without cause": func(s *rocket.Snapshot) { s.Status = rocket.StatusExploded },
		"stale pending":          func(s *rocket.Snapshot) { s.Pending = []rocket.Event{increased(channelA, 1, 1)} },
		"foreign pending":        func(s *rocket.Snapshot) { s.Pending = []rocket.Event{increased(channelB, 3, 1)} },
		"repeated pending": func(s *rocket.Snapshot) {
			s.Pending = []rocket.Event{increased(channelA, 3, 1), decreased(channelA, 3, 1)}
		},
	}

	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			s := valid()
			mutate(&s)
			if _, err := rocket.Restore(s); !errors.Is(err, rocket.ErrInvalidSnapshot) {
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
		got, err := rocket.NewChannel(in)
		if err != nil || got != channelA {
			t.Errorf("NewChannel(%q) = %q, %v; want %q", in, got, err, channelA)
		}
	}

	for _, bad := range []string{"", "not-a-uuid", "193270a9-c9cf-404a-8f83-838e71d9ae6z", "193270a9-c9cf-404a-8f83"} {
		if _, err := rocket.NewChannel(bad); !errors.Is(err, rocket.ErrInvalidChannel) {
			t.Errorf("NewChannel(%q) err = %v, want ErrInvalidChannel", bad, err)
		}
	}
}

func TestValueConstructorsRejectInvalidInput(t *testing.T) {
	if _, err := rocket.NewMessageNumber(0); !errors.Is(err, rocket.ErrInvalidMessageNumber) {
		t.Errorf("message number 0: %v", err)
	}
	if _, err := rocket.NewSpeed(-1); !errors.Is(err, rocket.ErrInvalidSpeed) {
		t.Errorf("speed -1: %v", err)
	}
	if _, err := rocket.NewRocketType(" "); !errors.Is(err, rocket.ErrInvalidRocketType) {
		t.Errorf("blank type: %v", err)
	}
	if _, err := rocket.NewMission(""); !errors.Is(err, rocket.ErrInvalidMission) {
		t.Errorf("blank mission: %v", err)
	}
	if _, err := rocket.NewExplosionReason(""); !errors.Is(err, rocket.ErrInvalidExplosionReason) {
		t.Errorf("blank reason: %v", err)
	}
	if _, err := rocket.NewMetadata(channelA, 1, time.Time{}); !errors.Is(err, rocket.ErrInvalidMessageTime) {
		t.Errorf("zero time: %v", err)
	}
	if _, err := rocket.ParseStatus("LANDED"); !errors.Is(err, rocket.ErrInvalidStatus) {
		t.Errorf("unknown status: %v", err)
	}
}

func expect(t *testing.T, ok bool, s rocket.Snapshot) {
	t.Helper()
	if !ok {
		t.Fatalf("unexpected state: %+v", s)
	}
}

func assertSnapshot(t *testing.T, got, want rocket.Snapshot) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot mismatch\n got: %+v\nwant: %+v", got, want)
	}
}
