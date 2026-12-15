package rocket

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

type Outcome int

const (
	OutcomeDuplicate Outcome = iota + 1
	OutcomeBuffered
	OutcomeApplied
	OutcomeIgnored
)

func (o Outcome) String() string {
	switch o {
	case OutcomeDuplicate:
		return "duplicate"
	case OutcomeBuffered:
		return "buffered"
	case OutcomeApplied:
		return "applied"
	case OutcomeIgnored:
		return "ignored"
	default:
		return "unknown"
	}
}

type IgnoredEvent struct {
	Event  Event
	Status Status
}

type Result struct {
	Outcome Outcome
	Applied []Event
	Ignored []IgnoredEvent
}

type Rocket struct {
	channel     Channel
	status      Status
	rocketType  RocketType
	speed       Speed
	mission     Mission
	reason      ExplosionReason
	launchedAt  time.Time
	updatedAt   time.Time
	lastApplied MessageNumber
	pending     map[MessageNumber]Event
}

func New(channel Channel) *Rocket {
	return &Rocket{
		channel: channel,
		status:  StatusAwaitingLaunch,
		pending: map[MessageNumber]Event{},
	}
}

func (r *Rocket) Channel() Channel {
	return r.channel
}

func (r *Rocket) Status() Status {
	return r.status
}

func (r *Rocket) Record(e Event) (Result, error) {
	meta := e.Meta()
	if meta.Channel != r.channel {
		return Result{}, fmt.Errorf("%w: rocket %s, event %s", ErrChannelMismatch, r.channel, meta.Channel)
	}
	if r.isDuplicate(meta.Number) {
		return Result{Outcome: OutcomeDuplicate}, nil
	}

	r.pending[meta.Number] = e
	result := Result{Outcome: OutcomeBuffered}
	for {
		current := r.lastApplied + 1
		next, ok := r.pending[current]
		if !ok { // lastApplied+1 isn't available, so we bail
			break
		}
		delete(r.pending, current) // we remove the current value
		r.lastApplied++

		outcome := r.transition(next, &result)
		if next.Meta().Number == meta.Number {
			result.Outcome = outcome
		}
	}
	return result, nil
}

func (r *Rocket) isDuplicate(n MessageNumber) bool {
	if n <= r.lastApplied {
		return true
	}
	_, pending := r.pending[n]
	return pending
}

func (r *Rocket) transition(e Event, result *Result) Outcome {
	to, allowed := r.status.next(e.Kind())
	if !allowed {
		result.Ignored = append(result.Ignored, IgnoredEvent{Event: e, Status: r.status})
		return OutcomeIgnored
	}
	e.apply(r)
	r.status = to
	r.updatedAt = e.Meta().Time
	result.Applied = append(result.Applied, e)
	return OutcomeApplied
}

type Snapshot struct {
	Channel         Channel
	Status          Status
	Type            RocketType
	Speed           Speed
	Mission         Mission
	ExplosionReason ExplosionReason
	LaunchedAt      time.Time
	UpdatedAt       time.Time
	LastApplied     MessageNumber
	Pending         []Event
}

func (r *Rocket) Snapshot() Snapshot {
	pending := make([]Event, 0, len(r.pending))
	for _, e := range r.pending {
		pending = append(pending, e)
	}
	slices.SortFunc(pending, func(a, b Event) int {
		return cmp.Compare(a.Meta().Number, b.Meta().Number)
	})
	return Snapshot{
		Channel:         r.channel,
		Status:          r.status,
		Type:            r.rocketType,
		Speed:           r.speed,
		Mission:         r.mission,
		ExplosionReason: r.reason,
		LaunchedAt:      r.launchedAt,
		UpdatedAt:       r.updatedAt,
		LastApplied:     r.lastApplied,
		Pending:         pending,
	}
}

func Restore(s Snapshot) (*Rocket, error) {
	if err := validateSnapshot(s); err != nil {
		return nil, err
	}
	r := &Rocket{
		channel:     s.Channel,
		status:      s.Status,
		rocketType:  s.Type,
		speed:       s.Speed,
		mission:     s.Mission,
		reason:      s.ExplosionReason,
		launchedAt:  s.LaunchedAt,
		updatedAt:   s.UpdatedAt,
		lastApplied: s.LastApplied,
		pending:     make(map[MessageNumber]Event, len(s.Pending)),
	}
	for _, e := range s.Pending {
		meta := e.Meta()
		if meta.Channel != s.Channel || meta.Number <= s.LastApplied {
			return nil, fmt.Errorf("%w: pending message %d does not fit rocket %s at %d",
				ErrInvalidSnapshot, meta.Number, s.Channel, s.LastApplied)
		}
		if _, exists := r.pending[meta.Number]; exists {
			return nil, fmt.Errorf("%w: pending message %d appears twice", ErrInvalidSnapshot, meta.Number)
		}
		r.pending[meta.Number] = e
	}
	return r, nil
}

func validateSnapshot(s Snapshot) error {
	if _, err := NewChannel(string(s.Channel)); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSnapshot, err)
	}
	if _, err := ParseStatus(string(s.Status)); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSnapshot, err)
	}
	if s.Speed < 0 {
		return fmt.Errorf("%w: %w", ErrInvalidSnapshot, ErrInvalidSpeed)
	}
	if s.Status.Visible() && (s.Type == "" || s.Mission == "") {
		return fmt.Errorf("%w: launched rocket without type or mission", ErrInvalidSnapshot)
	}
	if s.Status == StatusExploded && s.ExplosionReason == "" {
		return fmt.Errorf("%w: exploded rocket without reason", ErrInvalidSnapshot)
	}
	return nil
}
