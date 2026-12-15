package rocket

import (
	"fmt"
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
	want := &Rocket{
		channel:     channelA,
		status:      StatusExploded,
		rocketType:  "Falcon-9",
		speed:       2100,
		mission:     "SHUTTLE_MIR",
		reason:      "PRESSURE_VESSEL_FAILURE",
		launchedAt:  meta(channelA, 1).Time,
		updatedAt:   meta(channelA, 7).Time,
		lastApplied: 7,
		pending:     map[MessageNumber]Event{},
	}

	reversed := flight()
	slices.Reverse(reversed)

	tests := []struct {
		name   string
		events []Event
	}{
		{
			"in order",
			flight(),
		},
		{
			"reversed",
			reversed,
		},
	}
	for seed := range uint64(20) {
		events := flight()
		rand.New(rand.NewPCG(seed, seed)).Shuffle(len(events), func(i, j int) {
			events[i], events[j] = events[j], events[i]
		})
		tests = append(tests, struct {
			name   string
			events []Event
		}{
			fmt.Sprintf("shuffled %d", seed),
			events,
		})
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := New(channelA)
			recordAll(t, r, tt.events)

			assert.Equal(t, want, r)
		})
	}
}

func TestRecordIgnoresDuplicates(t *testing.T) {
	tests := []struct {
		name       string
		rocket     *Rocket
		event      Event
		want       Result
		wantRocket *Rocket
	}{
		{
			"launch redelivered",
			midFlightRocket(),
			launched(channelA, 1, 500),
			Result{
				Outcome: OutcomeDuplicate,
			},
			midFlightRocket(),
		},
		{
			"speed increase redelivered",
			midFlightRocket(),
			increased(channelA, 2, 3000),
			Result{
				Outcome: OutcomeDuplicate,
			},
			midFlightRocket(),
		},
		{
			"speed decrease redelivered",
			midFlightRocket(),
			decreased(channelA, 3, 1500),
			Result{
				Outcome: OutcomeDuplicate,
			},
			midFlightRocket(),
		},
		{
			"mission change redelivered",
			midFlightRocket(),
			missionChanged(channelA, 4, "SHUTTLE_MIR"),
			Result{
				Outcome: OutcomeDuplicate,
			},
			midFlightRocket(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.rocket.Record(tt.event)
			require.NoError(t, err)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantRocket, tt.rocket)
		})
	}
}

func TestRecordIgnoresDuplicateOfPendingMessage(t *testing.T) {
	r := &Rocket{
		channel: channelA,
		status:  StatusAwaitingLaunch,
		pending: map[MessageNumber]Event{
			3: increased(channelA, 3, 10),
		},
	}

	got, err := r.Record(increased(channelA, 3, 10))
	require.NoError(t, err)

	assert.Equal(t, Result{
		Outcome: OutcomeDuplicate,
	}, got)
	assert.Equal(t, &Rocket{
		channel: channelA,
		status:  StatusAwaitingLaunch,
		pending: map[MessageNumber]Event{
			3: increased(channelA, 3, 10),
		},
	}, r)
}

func TestRecordBuffersMessagesAfterGap(t *testing.T) {
	tests := []struct {
		name       string
		rocket     *Rocket
		event      Event
		want       Result
		wantRocket *Rocket
	}{
		{
			"first message after gap",
			flyingRocket(),
			increased(channelA, 3, 10),
			Result{
				Outcome: OutcomeBuffered,
			},
			&Rocket{
				channel:     channelA,
				status:      StatusInFlight,
				rocketType:  "Falcon-9",
				speed:       1000,
				mission:     "ARTEMIS",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 1).Time,
				lastApplied: 1,
				pending: map[MessageNumber]Event{
					3: increased(channelA, 3, 10),
				},
			},
		},
		{
			"further message after gap",
			&Rocket{
				channel:     channelA,
				status:      StatusInFlight,
				rocketType:  "Falcon-9",
				speed:       1000,
				mission:     "ARTEMIS",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 1).Time,
				lastApplied: 1,
				pending: map[MessageNumber]Event{
					3: increased(channelA, 3, 10),
					4: increased(channelA, 4, 20),
				},
			},
			increased(channelA, 5, 30),
			Result{
				Outcome: OutcomeBuffered,
			},
			&Rocket{
				channel:     channelA,
				status:      StatusInFlight,
				rocketType:  "Falcon-9",
				speed:       1000,
				mission:     "ARTEMIS",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 1).Time,
				lastApplied: 1,
				pending: map[MessageNumber]Event{
					3: increased(channelA, 3, 10),
					4: increased(channelA, 4, 20),
					5: increased(channelA, 5, 30),
				},
			},
		},
		{
			"speed change before launch",
			awaitingRocket(),
			increased(channelA, 2, 250),
			Result{
				Outcome: OutcomeBuffered,
			},
			&Rocket{
				channel: channelA,
				status:  StatusAwaitingLaunch,
				pending: map[MessageNumber]Event{
					2: increased(channelA, 2, 250),
				},
			},
		},
		{
			"speed change after explosion with a gap",
			explodedRocket(),
			increased(channelA, 4, 100),
			Result{
				Outcome: OutcomeBuffered,
			},
			&Rocket{
				channel:     channelA,
				status:      StatusExploded,
				rocketType:  "Falcon-9",
				speed:       1000,
				mission:     "ARTEMIS",
				reason:      "PRESSURE_VESSEL_FAILURE",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 2).Time,
				lastApplied: 2,
				pending: map[MessageNumber]Event{
					4: increased(channelA, 4, 100),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.rocket.Record(tt.event)
			require.NoError(t, err)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantRocket, tt.rocket)
		})
	}
}

func TestRecordReleasesBufferedMessagesWhenGapIsFilled(t *testing.T) {
	tests := []struct {
		name       string
		rocket     *Rocket
		event      Event
		want       Result
		wantRocket *Rocket
	}{
		{
			"gap filled in flight",
			&Rocket{
				channel:     channelA,
				status:      StatusInFlight,
				rocketType:  "Falcon-9",
				speed:       100,
				mission:     "ARTEMIS",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 1).Time,
				lastApplied: 1,
				pending: map[MessageNumber]Event{
					3: increased(channelA, 3, 10),
					4: increased(channelA, 4, 20),
					5: increased(channelA, 5, 30),
				},
			},
			increased(channelA, 2, 1),
			Result{
				Outcome: OutcomeApplied,
				Applied: []Event{
					increased(channelA, 2, 1),
					increased(channelA, 3, 10),
					increased(channelA, 4, 20),
					increased(channelA, 5, 30),
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusInFlight,
				rocketType:  "Falcon-9",
				speed:       161,
				mission:     "ARTEMIS",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 5).Time,
				lastApplied: 5,
				pending:     map[MessageNumber]Event{}, // pending drained
			},
		},
		{
			"launch releases held speed change",
			&Rocket{
				channel: channelA,
				status:  StatusAwaitingLaunch,
				pending: map[MessageNumber]Event{
					2: increased(channelA, 2, 250),
				},
			},
			launched(channelA, 1, 500),
			Result{
				Outcome: OutcomeApplied,
				Applied: []Event{
					launched(channelA, 1, 500),
					increased(channelA, 2, 250),
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusInFlight,
				rocketType:  "Falcon-9",
				speed:       750,
				mission:     "ARTEMIS",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 2).Time,
				lastApplied: 2,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"gap filled after restore",
			&Rocket{
				channel:     channelA,
				status:      StatusInFlight,
				rocketType:  "Falcon-9",
				speed:       510,
				mission:     "ARTEMIS",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 2).Time,
				lastApplied: 2,
				pending: map[MessageNumber]Event{
					4: increased(channelA, 4, 7),
					5: decreased(channelA, 5, 3),
				},
			},
			increased(channelA, 3, 1),
			Result{
				Outcome: OutcomeApplied,
				Applied: []Event{
					increased(channelA, 3, 1),
					increased(channelA, 4, 7),
					decreased(channelA, 5, 3),
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusInFlight,
				rocketType:  "Falcon-9",
				speed:       515,
				mission:     "ARTEMIS",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 5).Time,
				lastApplied: 5,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"gap filled after explosion",
			&Rocket{
				channel:     channelA,
				status:      StatusExploded,
				rocketType:  "Falcon-9",
				speed:       500,
				mission:     "ARTEMIS",
				reason:      "PRESSURE_VESSEL_FAILURE",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 2).Time,
				lastApplied: 2,
				pending: map[MessageNumber]Event{
					4: increased(channelA, 4, 100),
				},
			},
			missionChanged(channelA, 3, "APOLLO"),
			Result{
				Outcome: OutcomeIgnored,
				Ignored: []IgnoredEvent{
					{
						Event:  missionChanged(channelA, 3, "APOLLO"),
						Status: StatusExploded,
					},
					{
						Event:  increased(channelA, 4, 100),
						Status: StatusExploded,
					},
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusExploded,
				rocketType:  "Falcon-9",
				speed:       500,
				mission:     "ARTEMIS",
				reason:      "PRESSURE_VESSEL_FAILURE",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 2).Time,
				lastApplied: 4,
				pending:     map[MessageNumber]Event{},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.rocket.Record(tt.event)
			require.NoError(t, err)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantRocket, tt.rocket)
		})
	}
}

func TestAwaitingLaunchIsNotVisible(t *testing.T) {
	assert.False(t, StatusAwaitingLaunch.Visible())
}

func TestSpeedNeverGoesBelowZero(t *testing.T) {
	r := flyingRocket()

	got, err := r.Record(decreased(channelA, 2, 5000))
	require.NoError(t, err)

	assert.Equal(t, Result{
		Outcome: OutcomeApplied,
		Applied: []Event{
			decreased(channelA, 2, 5000),
		},
	}, got)
	assert.Equal(t, &Rocket{
		channel:     channelA,
		status:      StatusInFlight,
		rocketType:  "Falcon-9",
		speed:       0,
		mission:     "ARTEMIS",
		launchedAt:  meta(channelA, 1).Time,
		updatedAt:   meta(channelA, 2).Time,
		lastApplied: 2,
		pending:     map[MessageNumber]Event{},
	}, r)
}

func TestSpeedIncreaseSaturates(t *testing.T) {
	// extreme values test
	assert.Equal(t, Speed(math.MaxInt64), Speed(math.MaxInt64-1).Increase(10))
}

func TestRecordRejectsEventForAnotherRocket(t *testing.T) {
	r := awaitingRocket()

	got, err := r.Record(launched(channelB, 1, 100))
	require.ErrorIs(t, err, ErrChannelMismatch)

	assert.Equal(t, Result{}, got)
	assert.Equal(t, awaitingRocket(), r)
}

func TestSnapshot(t *testing.T) {
	r := &Rocket{
		channel:     channelA,
		status:      StatusInFlight,
		rocketType:  "Falcon-9",
		speed:       510,
		mission:     "ARTEMIS",
		launchedAt:  meta(channelA, 1).Time,
		updatedAt:   meta(channelA, 2).Time,
		lastApplied: 2,
		pending: map[MessageNumber]Event{
			5: decreased(channelA, 5, 3),
			4: increased(channelA, 4, 7),
		},
	}

	assert.Equal(t, Snapshot{
		Channel:     channelA,
		Status:      StatusInFlight,
		Type:        "Falcon-9",
		Speed:       510,
		Mission:     "ARTEMIS",
		LaunchedAt:  meta(channelA, 1).Time,
		UpdatedAt:   meta(channelA, 2).Time,
		LastApplied: 2,
		Pending: []Event{
			increased(channelA, 4, 7),
			decreased(channelA, 5, 3),
		},
	}, r.Snapshot())
}

func TestRestore(t *testing.T) {
	snapshot := Snapshot{
		Channel:     channelA,
		Status:      StatusInFlight,
		Type:        "Falcon-9",
		Speed:       510,
		Mission:     "ARTEMIS",
		LaunchedAt:  meta(channelA, 1).Time,
		UpdatedAt:   meta(channelA, 2).Time,
		LastApplied: 2,
		Pending: []Event{
			increased(channelA, 4, 7),
			decreased(channelA, 5, 3),
		},
	}

	got, err := Restore(snapshot)
	require.NoError(t, err)

	assert.Equal(t, &Rocket{
		channel:     channelA,
		status:      StatusInFlight,
		rocketType:  "Falcon-9",
		speed:       510,
		mission:     "ARTEMIS",
		launchedAt:  meta(channelA, 1).Time,
		updatedAt:   meta(channelA, 2).Time,
		lastApplied: 2,
		pending: map[MessageNumber]Event{
			4: increased(channelA, 4, 7),
			5: decreased(channelA, 5, 3),
		},
	}, got)
}

func TestRestoreRejectsInvalidSnapshots(t *testing.T) {
	tests := []struct {
		name     string
		snapshot Snapshot
	}{
		{
			"unknown status",
			Snapshot{
				Channel:     channelA,
				Status:      "ORBITING",
				Type:        "Falcon-9",
				Speed:       1000,
				Mission:     "ARTEMIS",
				LaunchedAt:  meta(channelA, 1).Time,
				UpdatedAt:   meta(channelA, 1).Time,
				LastApplied: 1,
				Pending:     []Event{},
			},
		},
		{
			"bad channel",
			Snapshot{
				Channel:     "not-a-uuid",
				Status:      StatusInFlight,
				Type:        "Falcon-9",
				Speed:       1000,
				Mission:     "ARTEMIS",
				LaunchedAt:  meta(channelA, 1).Time,
				UpdatedAt:   meta(channelA, 1).Time,
				LastApplied: 1,
				Pending:     []Event{},
			},
		},
		{
			"negative speed",
			Snapshot{
				Channel:     channelA,
				Status:      StatusInFlight,
				Type:        "Falcon-9",
				Speed:       -1,
				Mission:     "ARTEMIS",
				LaunchedAt:  meta(channelA, 1).Time,
				UpdatedAt:   meta(channelA, 1).Time,
				LastApplied: 1,
				Pending:     []Event{},
			},
		},
		{
			"launched without type",
			Snapshot{
				Channel:     channelA,
				Status:      StatusInFlight,
				Type:        "",
				Speed:       1000,
				Mission:     "ARTEMIS",
				LaunchedAt:  meta(channelA, 1).Time,
				UpdatedAt:   meta(channelA, 1).Time,
				LastApplied: 1,
				Pending:     []Event{},
			},
		},
		{
			"exploded without cause",
			Snapshot{
				Channel:     channelA,
				Status:      StatusExploded,
				Type:        "Falcon-9",
				Speed:       1000,
				Mission:     "ARTEMIS",
				LaunchedAt:  meta(channelA, 1).Time,
				UpdatedAt:   meta(channelA, 1).Time,
				LastApplied: 1,
				Pending:     []Event{},
			},
		},
		{
			"stale pending",
			Snapshot{
				Channel:     channelA,
				Status:      StatusInFlight,
				Type:        "Falcon-9",
				Speed:       1000,
				Mission:     "ARTEMIS",
				LaunchedAt:  meta(channelA, 1).Time,
				UpdatedAt:   meta(channelA, 1).Time,
				LastApplied: 1,
				Pending: []Event{
					increased(channelA, 1, 1),
				},
			},
		},
		{
			"foreign pending",
			Snapshot{
				Channel:     channelA,
				Status:      StatusInFlight,
				Type:        "Falcon-9",
				Speed:       1000,
				Mission:     "ARTEMIS",
				LaunchedAt:  meta(channelA, 1).Time,
				UpdatedAt:   meta(channelA, 1).Time,
				LastApplied: 1,
				Pending: []Event{
					increased(channelB, 3, 1),
				},
			},
		},
		{
			"repeated pending",
			Snapshot{
				Channel:     channelA,
				Status:      StatusInFlight,
				Type:        "Falcon-9",
				Speed:       1000,
				Mission:     "ARTEMIS",
				LaunchedAt:  meta(channelA, 1).Time,
				UpdatedAt:   meta(channelA, 1).Time,
				LastApplied: 1,
				Pending: []Event{
					increased(channelA, 3, 1),
					decreased(channelA, 3, 1),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Restore(tt.snapshot)
			require.ErrorIs(t, err, ErrInvalidSnapshot)

			assert.Nil(t, got)
		})
	}
}

func TestNewChannel(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  Channel
	}{
		{
			"uppercase with surrounding spaces",
			" 193270A9-C9CF-404A-8F83-838E71D9AE67 ",
			channelA,
		},
		{
			"without hyphens",
			"193270a9c9cf404a8f83838e71d9ae67",
			channelA,
		},
		{
			"urn prefix",
			"urn:uuid:193270a9-c9cf-404a-8f83-838e71d9ae67",
			channelA,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewChannel(tt.input)
			require.NoError(t, err)

			assert.Equal(t, tt.want, got)
		})
	}
}

func TestNewChannelRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{
			"empty",
			"",
		},
		{
			"not a uuid",
			"not-a-uuid",
		},
		{
			"invalid character",
			"193270a9-c9cf-404a-8f83-838e71d9ae6z",
		},
		{
			"truncated",
			"193270a9-c9cf-404a-8f83",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewChannel(tt.input)
			require.ErrorIs(t, err, ErrInvalidChannel)

			assert.Empty(t, got)
		})
	}
}

func TestValueConstructorsRejectInvalidInput(t *testing.T) {
	tests := []struct {
		name      string
		construct func() error
		want      error
	}{
		{
			"message number zero",
			func() error {
				_, err := NewMessageNumber(0)
				return err
			},
			ErrInvalidMessageNumber,
		},
		{
			"negative speed",
			func() error {
				_, err := NewSpeed(-1)
				return err
			},
			ErrInvalidSpeed,
		},
		{
			"blank rocket type",
			func() error {
				_, err := NewRocketType(" ")
				return err
			},
			ErrInvalidRocketType,
		},
		{
			"empty mission",
			func() error {
				_, err := NewMission("")
				return err
			},
			ErrInvalidMission,
		},
		{
			"empty explosion reason",
			func() error {
				_, err := NewExplosionReason("")
				return err
			},
			ErrInvalidExplosionReason,
		},
		{
			"zero message time",
			func() error {
				_, err := NewMetadata(channelA, 1, time.Time{})
				return err
			},
			ErrInvalidMessageTime,
		},
		{
			"unknown status",
			func() error {
				_, err := ParseStatus("LANDED")
				return err
			},
			ErrInvalidStatus,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.ErrorIs(t, tt.construct(), tt.want)
		})
	}
}

func midFlightRocket() *Rocket {
	return &Rocket{
		channel:     channelA,
		status:      StatusInFlight,
		rocketType:  "Falcon-9",
		speed:       2000,
		mission:     "SHUTTLE_MIR",
		launchedAt:  meta(channelA, 1).Time,
		updatedAt:   meta(channelA, 4).Time,
		lastApplied: 4,
		pending:     map[MessageNumber]Event{},
	}
}
