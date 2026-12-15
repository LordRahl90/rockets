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

type fakeStore struct {
	rockets  map[rocket.Channel]*rocket.Rocket
	err      error
	override *rocket.Rocket
}

func newFakeStore() *fakeStore {
	return &fakeStore{rockets: map[rocket.Channel]*rocket.Rocket{}}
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
	r, ok := s.rockets[channel]
	if !ok {
		r = rocket.New(channel)
		s.rockets[channel] = r
	}
	_, err := fn(r)
	return err
}

var start = time.Date(2026, 12, 13, 6, 42, 25, 0, time.UTC)

func metadata(channel rocket.Channel, number rocket.MessageNumber) rocket.Metadata {
	return rocket.Metadata{Channel: channel, Number: number, Time: start.Add(time.Duration(number) * time.Second)}
}

func launched(channel rocket.Channel) rocket.Event {
	return rocket.Launched{Metadata: metadata(channel, 1), Type: "Thor-Agena", LaunchSpeed: 500, Mission: "SKYLAB"}
}

func speedIncreased(channel rocket.Channel, number rocket.MessageNumber, by rocket.Speed) rocket.Event {
	return rocket.SpeedIncreased{Metadata: metadata(channel, number), By: by}
}

func exploded(channel rocket.Channel, number rocket.MessageNumber) rocket.Event {
	return rocket.Exploded{Metadata: metadata(channel, number), Reason: "PRESSURE_VESSEL_FAILURE"}
}

func TestIngesterReceiveReturnsDomainOutcome(t *testing.T) {
	store := newFakeStore()
	ingester := NewIngester(store)

	steps := []struct {
		name  string
		event rocket.Event
		want  rocket.Outcome
	}{
		{"gap is buffered", speedIncreased(channelA, 2, 100), rocket.OutcomeBuffered},
		{"launch applies", launched(channelA), rocket.OutcomeApplied},
		{"redelivery is duplicate", speedIncreased(channelA, 2, 100), rocket.OutcomeDuplicate},
		{"explosion applies", exploded(channelA, 3), rocket.OutcomeApplied},
		{"after explosion is ignored", speedIncreased(channelA, 4, 100), rocket.OutcomeIgnored},
	}
	for _, step := range steps {
		got, err := ingester.Receive(t.Context(), step.event)
		require.NoError(t, err, step.name)
		assert.Equal(t, step.want, got, step.name)
	}

	require.Contains(t, store.rockets, channelA)
	s := store.rockets[channelA].Snapshot()
	assert.Equal(t, rocket.StatusExploded, s.Status)
	assert.Equal(t, rocket.Speed(600), s.Speed)
	assert.Equal(t, rocket.MessageNumber(4), s.LastApplied)
}

func TestIngesterReceiveKeepsRocketsApart(t *testing.T) {
	store := newFakeStore()
	ingester := NewIngester(store)

	for _, e := range []rocket.Event{launched(channelA), launched(channelB), speedIncreased(channelB, 2, 50)} {
		_, err := ingester.Receive(t.Context(), e)
		require.NoError(t, err)
	}

	require.Contains(t, store.rockets, channelA)
	require.Contains(t, store.rockets, channelB)
	assert.Equal(t, rocket.Speed(500), store.rockets[channelA].Snapshot().Speed)
	assert.Equal(t, rocket.Speed(550), store.rockets[channelB].Snapshot().Speed)
}

func TestIngesterReceiveWrapsStoreError(t *testing.T) {
	storeErr := errors.New("database down")
	store := newFakeStore()
	store.err = storeErr

	_, err := NewIngester(store).Receive(t.Context(), launched(channelA))
	require.ErrorIs(t, err, storeErr)
	assert.NotEqual(t, storeErr.Error(), err.Error())
}

func TestIngesterReceivePropagatesRecordError(t *testing.T) {
	store := newFakeStore()
	store.override = rocket.New(channelB)

	_, err := NewIngester(store).Receive(t.Context(), launched(channelA))
	require.ErrorIs(t, err, rocket.ErrChannelMismatch)
	assert.Equal(t, rocket.StatusAwaitingLaunch, store.override.Status())
}
