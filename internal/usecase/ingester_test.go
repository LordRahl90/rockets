package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	"rockets/internal/domain/rocket"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	channelA rocket.Channel = "467cbde6-01a1-5883-b6df-9bb52c2a468d"
	channelB rocket.Channel = "94d2d901-8dbc-5fa1-8b49-7c50972e76a1"
)

var start = time.Date(2026, 12, 13, 6, 42, 25, 0, time.UTC)

func TestIngesterReceive(t *testing.T) {
	tests := []struct {
		name         string
		store        *fakeStore
		event        rocket.Event
		want         rocket.Outcome
		wantSnapshot rocket.Snapshot
	}{
		{
			"gap is buffered",
			storeWith(t, nil),
			speedIncreased(channelA, 2, 100),
			rocket.OutcomeBuffered,
			rocket.Snapshot{
				Channel: channelA,
				Status:  rocket.StatusAwaitingLaunch,
				Pending: []rocket.Event{
					speedIncreased(channelA, 2, 100),
				},
			},
		},
		{
			"launch applies",
			storeWith(t, []rocket.Event{
				speedIncreased(channelA, 2, 100),
			}),
			launched(channelA),
			rocket.OutcomeApplied,
			rocket.Snapshot{
				Channel:     channelA,
				Status:      rocket.StatusInFlight,
				Type:        "Thor-Agena",
				Speed:       600,
				Mission:     "SKYLAB",
				LaunchedAt:  metadata(channelA, 1).Time,
				UpdatedAt:   metadata(channelA, 2).Time,
				LastApplied: 2,
				Pending:     []rocket.Event{},
			},
		},
		{
			"redelivery is duplicate",
			storeWith(t, []rocket.Event{
				speedIncreased(channelA, 2, 100),
				launched(channelA),
			}),
			speedIncreased(channelA, 2, 100),
			rocket.OutcomeDuplicate,
			rocket.Snapshot{
				Channel:     channelA,
				Status:      rocket.StatusInFlight,
				Type:        "Thor-Agena",
				Speed:       600,
				Mission:     "SKYLAB",
				LaunchedAt:  metadata(channelA, 1).Time,
				UpdatedAt:   metadata(channelA, 2).Time,
				LastApplied: 2,
				Pending:     []rocket.Event{},
			},
		},
		{
			"explosion applies",
			storeWith(t, []rocket.Event{
				speedIncreased(channelA, 2, 100),
				launched(channelA),
			}),
			exploded(channelA, 3),
			rocket.OutcomeApplied,
			rocket.Snapshot{
				Channel:         channelA,
				Status:          rocket.StatusExploded,
				Type:            "Thor-Agena",
				Speed:           600,
				Mission:         "SKYLAB",
				ExplosionReason: "PRESSURE_VESSEL_FAILURE",
				LaunchedAt:      metadata(channelA, 1).Time,
				UpdatedAt:       metadata(channelA, 3).Time,
				LastApplied:     3,
				Pending:         []rocket.Event{},
			},
		},
		{
			"after explosion is ignored",
			storeWith(t, []rocket.Event{
				speedIncreased(channelA, 2, 100),
				launched(channelA),
				exploded(channelA, 3),
			}),
			speedIncreased(channelA, 4, 100),
			rocket.OutcomeIgnored,
			rocket.Snapshot{
				Channel:         channelA,
				Status:          rocket.StatusExploded,
				Type:            "Thor-Agena",
				Speed:           600,
				Mission:         "SKYLAB",
				ExplosionReason: "PRESSURE_VESSEL_FAILURE",
				LaunchedAt:      metadata(channelA, 1).Time,
				UpdatedAt:       metadata(channelA, 3).Time,
				LastApplied:     4,
				Pending:         []rocket.Event{},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewIngester(tt.store).Receive(t.Context(), tt.event)
			require.NoError(t, err)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, map[rocket.Channel]rocket.Snapshot{
				channelA: tt.wantSnapshot,
			}, tt.store.snapshots())
		})
	}
}

func TestIngesterReceiveKeepsRocketsApart(t *testing.T) {
	store := storeWith(t, []rocket.Event{
		launched(channelA),
		launched(channelB),
	})
	want := map[rocket.Channel]rocket.Snapshot{
		channelA: {
			Channel:     channelA,
			Status:      rocket.StatusInFlight,
			Type:        "Thor-Agena",
			Speed:       500,
			Mission:     "SKYLAB",
			LaunchedAt:  metadata(channelA, 1).Time,
			UpdatedAt:   metadata(channelA, 1).Time,
			LastApplied: 1,
			Pending:     []rocket.Event{},
		},
		channelB: {
			Channel:     channelB,
			Status:      rocket.StatusInFlight,
			Type:        "Thor-Agena",
			Speed:       550,
			Mission:     "SKYLAB",
			LaunchedAt:  metadata(channelB, 1).Time,
			UpdatedAt:   metadata(channelB, 2).Time,
			LastApplied: 2,
			Pending:     []rocket.Event{},
		},
	}

	got, err := NewIngester(store).Receive(t.Context(), speedIncreased(channelB, 2, 50))
	require.NoError(t, err)

	assert.Equal(t, rocket.OutcomeApplied, got)
	assert.Equal(t, want, store.snapshots())
}

func TestIngesterReceiveWrapsStoreError(t *testing.T) {
	storeErr := errors.New("database down")
	store := newFakeStore()
	store.err = storeErr

	_, err := NewIngester(store).Receive(t.Context(), launched(channelA))
	require.ErrorIs(t, err, storeErr)
	assert.EqualError(t, err, "record message 1 for rocket 467cbde6-01a1-5883-b6df-9bb52c2a468d: database down")
}

func TestIngesterReceivePropagatesRecordError(t *testing.T) {
	store := newFakeStore()
	store.override = rocket.New(channelB)
	want := rocket.Snapshot{
		Channel: channelB,
		Status:  rocket.StatusAwaitingLaunch,
		Pending: []rocket.Event{},
	}

	_, err := NewIngester(store).Receive(t.Context(), launched(channelA))
	require.ErrorIs(t, err, rocket.ErrChannelMismatch)
	assert.Equal(t, want, store.override.Snapshot())
}

type fakeStore struct {
	rockets  map[rocket.Channel]*rocket.Rocket
	err      error
	override *rocket.Rocket
}

func (s *fakeStore) rocket(channel rocket.Channel) *rocket.Rocket {
	r, ok := s.rockets[channel]
	if !ok {
		r = rocket.New(channel)
		s.rockets[channel] = r
	}
	return r
}

func (s *fakeStore) snapshots() map[rocket.Channel]rocket.Snapshot {
	out := make(map[rocket.Channel]rocket.Snapshot, len(s.rockets))
	for channel, r := range s.rockets {
		out[channel] = r.Snapshot()
	}
	return out
}

func (s *fakeStore) Update(
	_ context.Context,
	channel rocket.Channel,
	fn func(*rocket.Rocket) (rocket.Result, error),
) error {
	if s.err != nil {
		return s.err
	}
	if s.override != nil {
		_, err := fn(s.override)
		return err
	}
	_, err := fn(s.rocket(channel))
	return err
}

func storeWith(t *testing.T, events []rocket.Event) *fakeStore {
	t.Helper()
	s := newFakeStore()
	for _, e := range events {
		r := s.rocket(e.Meta().Channel)
		_, err := r.Record(e)
		require.NoError(t, err)
	}
	return s
}

func speedIncreased(channel rocket.Channel, number rocket.MessageNumber, by rocket.Speed) rocket.Event {
	return rocket.SpeedIncreased{
		Metadata: metadata(channel, number),
		By:       by,
	}
}

func launched(channel rocket.Channel) rocket.Event {
	return rocket.Launched{
		Metadata:    metadata(channel, 1),
		Type:        "Thor-Agena",
		LaunchSpeed: 500,
		Mission:     "SKYLAB",
	}
}

func metadata(channel rocket.Channel, number rocket.MessageNumber) rocket.Metadata {
	return rocket.Metadata{
		Channel: channel,
		Number:  number,
		Time:    start.Add(time.Duration(number) * time.Second),
	}
}

func exploded(channel rocket.Channel, number rocket.MessageNumber) rocket.Event {
	return rocket.Exploded{
		Metadata: metadata(channel, number),
		Reason:   "PRESSURE_VESSEL_FAILURE",
	}
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		rockets: map[rocket.Channel]*rocket.Rocket{},
	}
}
