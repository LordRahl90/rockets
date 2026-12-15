package usecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"rockets/internal/domain/rocket"
	"rockets/internal/usecase"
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

func (s *fakeStore) Update(_ context.Context, channel rocket.Channel, fn func(*rocket.Rocket) (rocket.Result, error)) error {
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
	ingester := usecase.NewIngester(store)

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
		if err != nil {
			t.Fatalf("%s: Receive: %v", step.name, err)
		}
		if got != step.want {
			t.Errorf("%s: outcome = %s, want %s", step.name, got, step.want)
		}
	}

	s := store.rockets[channelA].Snapshot()
	if s.Status != rocket.StatusExploded || s.Speed != 600 || s.LastApplied != 4 {
		t.Errorf("snapshot = %+v, want EXPLODED at speed 600 with last message 4", s)
	}
}

func TestIngesterReceiveKeepsRocketsApart(t *testing.T) {
	store := newFakeStore()
	ingester := usecase.NewIngester(store)

	for _, e := range []rocket.Event{launched(channelA), launched(channelB), speedIncreased(channelB, 2, 50)} {
		if _, err := ingester.Receive(t.Context(), e); err != nil {
			t.Fatalf("Receive: %v", err)
		}
	}

	if got := store.rockets[channelA].Snapshot().Speed; got != 500 {
		t.Errorf("rocket A speed = %d, want 500", got)
	}
	if got := store.rockets[channelB].Snapshot().Speed; got != 550 {
		t.Errorf("rocket B speed = %d, want 550", got)
	}
}

func TestIngesterReceiveWrapsStoreError(t *testing.T) {
	storeErr := errors.New("database down")
	store := newFakeStore()
	store.err = storeErr

	_, err := usecase.NewIngester(store).Receive(t.Context(), launched(channelA))
	if !errors.Is(err, storeErr) {
		t.Fatalf("err = %v, want it to wrap %v", err, storeErr)
	}
	if err.Error() == storeErr.Error() {
		t.Errorf("err = %q, want added context", err)
	}
}

func TestIngesterReceivePropagatesRecordError(t *testing.T) {
	store := newFakeStore()
	store.override = rocket.New(channelB)

	_, err := usecase.NewIngester(store).Receive(t.Context(), launched(channelA))
	if !errors.Is(err, rocket.ErrChannelMismatch) {
		t.Fatalf("err = %v, want ErrChannelMismatch", err)
	}
	if store.override.Status() != rocket.StatusAwaitingLaunch {
		t.Errorf("status = %s, want rocket unchanged", store.override.Status())
	}
}
