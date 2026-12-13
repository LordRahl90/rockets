package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"rockets/internal/domain/rocket"
)

var (
	ErrNotFound         = errors.New("rocket not found")
	ErrInvalidSortField = errors.New("invalid sort field")
	ErrInvalidSortOrder = errors.New("invalid sort order")
)

type SortField string

const (
	SortByChannel    SortField = "channel"
	SortByType       SortField = "type"
	SortBySpeed      SortField = "speed"
	SortByMission    SortField = "mission"
	SortByStatus     SortField = "status"
	SortByLaunchedAt SortField = "launchedAt"
)

var SortFields = []SortField{SortByChannel, SortByType, SortBySpeed, SortByMission, SortByStatus, SortByLaunchedAt}

func ParseSortField(s string) (SortField, error) {
	if s == "" {
		return SortByChannel, nil
	}
	for _, f := range SortFields {
		if string(f) == s {
			return f, nil
		}
	}
	return "", fmt.Errorf("%w: %q", ErrInvalidSortField, s)
}

type SortOrder string

const (
	Ascending  SortOrder = "asc"
	Descending SortOrder = "desc"
)

func ParseSortOrder(s string) (SortOrder, error) {
	switch SortOrder(s) {
	case "":
		return Ascending, nil
	case Ascending, Descending:
		return SortOrder(s), nil
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidSortOrder, s)
	}
}

type ListOptions struct {
	Sort  SortField
	Order SortOrder
}

type MessageState string

const (
	MessagePending MessageState = "pending"
	MessageApplied MessageState = "applied"
	MessageIgnored MessageState = "ignored"
)

type MessageRecord struct {
	Event       rocket.Event
	State       MessageState
	ReceivedAt  time.Time
	ProcessedAt time.Time
}

type rocketReader interface {
	Get(ctx context.Context, channel rocket.Channel) (rocket.Snapshot, error)
	List(ctx context.Context, opts ListOptions) ([]rocket.Snapshot, error)
	Messages(ctx context.Context, channel rocket.Channel) ([]MessageRecord, error)
}

type Queries struct {
	rockets rocketReader
}

func NewQueries(rockets rocketReader) *Queries {
	return &Queries{rockets: rockets}
}

func (q *Queries) Get(ctx context.Context, channel rocket.Channel) (rocket.Snapshot, error) {
	s, err := q.rockets.Get(ctx, channel)
	if err != nil {
		return rocket.Snapshot{}, err
	}
	if !s.Status.Visible() {
		return rocket.Snapshot{}, ErrNotFound
	}
	return s, nil
}

func (q *Queries) Messages(ctx context.Context, channel rocket.Channel) ([]MessageRecord, error) {
	if _, err := q.Get(ctx, channel); err != nil {
		return nil, err
	}
	return q.rockets.Messages(ctx, channel)
}

func (q *Queries) List(ctx context.Context, opts ListOptions) ([]rocket.Snapshot, error) {
	if opts.Sort == "" {
		opts.Sort = SortByChannel
	}
	if opts.Order == "" {
		opts.Order = Ascending
	}
	all, err := q.rockets.List(ctx, opts)
	if err != nil {
		return nil, err
	}
	visible := make([]rocket.Snapshot, 0, len(all))
	for _, s := range all {
		if s.Status.Visible() {
			visible = append(visible, s)
		}
	}
	return visible, nil
}
