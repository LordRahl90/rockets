package persistence

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"rockets/internal/adapter/codec"
	"rockets/internal/adapter/persistence/sqlcdb"
	"rockets/internal/domain/rocket"
	"rockets/internal/usecase"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const defaultLockTimeout = 5 * time.Second

type Store struct {
	pool        *pgxpool.Pool
	queries     *sqlcdb.Queries
	lockTimeout time.Duration
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{
		pool:        pool,
		queries:     sqlcdb.New(pool),
		lockTimeout: defaultLockTimeout,
	}
}

func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

func (s *Store) Update(
	ctx context.Context,
	channel rocket.Channel,
	fn func(*rocket.Rocket) (rocket.Result, error),
) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction for rocket %s: %w", channel, err)
	}
	defer func() {
		if err := tx.Rollback(context.WithoutCancel(ctx)); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			slog.ErrorContext(ctx, "rollback transaction", "channel", channel, "error", err)
		}
	}()

	q := s.queries.WithTx(tx)
	if err := q.SetLockTimeout(ctx, fmt.Sprintf("%dms", s.lockTimeout.Milliseconds())); err != nil {
		return fmt.Errorf("set lock timeout: %w", err)
	}
	if err := q.EnsureRocket(ctx, channel.String()); err != nil {
		return fmt.Errorf("ensure rocket %s: %w", channel, err)
	}
	row, err := q.GetRocketForUpdate(ctx, channel.String())
	if err != nil {
		return fmt.Errorf("lock rocket %s: %w", channel, err)
	}
	pending, err := loadPending(ctx, q, channel)
	if err != nil {
		return err
	}
	snapshot := toSnapshot(row)
	snapshot.Pending = pending
	r, err := rocket.Restore(snapshot)
	if err != nil {
		return fmt.Errorf("restore rocket %s: %w", channel, err)
	}

	result, err := fn(r)
	if err != nil {
		return err
	}

	after := r.Snapshot()
	if err := saveMessages(ctx, q, pending, after.Pending, result); err != nil {
		return err
	}
	if err := q.SaveRocket(ctx, toSaveParams(after)); err != nil {
		return fmt.Errorf("save rocket %s: %w", channel, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit rocket %s: %w", channel, err)
	}
	return nil
}

func loadPending(ctx context.Context, q *sqlcdb.Queries, channel rocket.Channel) ([]rocket.Event, error) {
	payloads, err := q.ListPendingMessages(ctx, channel.String())
	if err != nil {
		return nil, fmt.Errorf("load pending messages of rocket %s: %w", channel, err)
	}
	events := make([]rocket.Event, 0, len(payloads))
	for _, payload := range payloads {
		e, err := codec.Decode(payload)
		if err != nil {
			return nil, fmt.Errorf("decode pending message of rocket %s: %w", channel, err)
		}
		events = append(events, e)
	}
	return events, nil
}

func saveMessages(ctx context.Context, q *sqlcdb.Queries, before, after []rocket.Event, result rocket.Result) error {
	known := make(map[rocket.MessageNumber]bool, len(before))
	for _, e := range before {
		known[e.Meta().Number] = true
	}
	for _, e := range after {
		if known[e.Meta().Number] {
			continue
		}
		m, err := toMessage(e)
		if err != nil {
			return err
		}
		if err := q.InsertPendingMessage(ctx, sqlcdb.InsertPendingMessageParams(m)); err != nil {
			return fmt.Errorf("store pending message %d of rocket %s: %w", e.Meta().Number, e.Meta().Channel, err)
		}
	}
	for _, e := range result.Applied {
		if err := markProcessed(ctx, q, e, usecase.MessageApplied); err != nil {
			return err
		}
	}
	for _, ignored := range result.Ignored {
		if err := markProcessed(ctx, q, ignored.Event, usecase.MessageIgnored); err != nil {
			return err
		}
	}
	return nil
}

type message struct {
	Channel       string
	MessageNumber int64
	MessageType   string
	MessageTime   pgtype.Timestamptz
	Payload       []byte
}

func toMessage(e rocket.Event) (message, error) {
	meta := e.Meta()
	payload, err := codec.Encode(e)
	if err != nil {
		return message{}, fmt.Errorf("encode message %d of rocket %s: %w", meta.Number, meta.Channel, err)
	}
	return message{
		Channel:       meta.Channel.String(),
		MessageNumber: int64(meta.Number),
		MessageType:   string(e.Kind()),
		MessageTime:   toTimestamptz(meta.Time),
		Payload:       payload,
	}, nil
}

func markProcessed(ctx context.Context, q *sqlcdb.Queries, e rocket.Event, state usecase.MessageState) error {
	m, err := toMessage(e)
	if err != nil {
		return err
	}
	err = q.MarkMessageProcessed(ctx, sqlcdb.MarkMessageProcessedParams{
		Channel:       m.Channel,
		MessageNumber: m.MessageNumber,
		MessageType:   m.MessageType,
		MessageTime:   m.MessageTime,
		Payload:       m.Payload,
		State:         string(state),
	})
	if err != nil {
		return fmt.Errorf("mark message %d of rocket %s %s: %w", e.Meta().Number, e.Meta().Channel, state, err)
	}
	return nil
}

func (s *Store) Messages(ctx context.Context, channel rocket.Channel, page usecase.Page) (usecase.MessagePage, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return usecase.MessagePage{}, fmt.Errorf("begin read of rocket %s messages: %w", channel, err)
	}
	defer func() {
		if err := tx.Rollback(context.WithoutCancel(ctx)); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			slog.ErrorContext(ctx, "rollback read transaction", "channel", channel, "error", err)
		}
	}()
	q := s.queries.WithTx(tx)

	total, err := q.CountRocketMessages(ctx, channel.String())
	if err != nil {
		return usecase.MessagePage{}, fmt.Errorf("count messages of rocket %s: %w", channel, err)
	}
	result := usecase.MessagePage{
		Records:      []usecase.MessageRecord{},
		Page:         page,
		TotalRecords: total,
	}
	offset := page.Offset()
	if offset >= total {
		return result, nil
	}

	rows, err := q.ListRocketMessages(ctx, sqlcdb.ListRocketMessagesParams{
		Channel:    channel.String(),
		PageOffset: int32(offset),
		PageSize:   int32(page.Size),
	})
	if err != nil {
		return usecase.MessagePage{}, fmt.Errorf("list messages of rocket %s: %w", channel, err)
	}
	for _, row := range rows {
		e, err := codec.Decode(row.Payload)
		if err != nil {
			return usecase.MessagePage{}, fmt.Errorf("decode message %d of rocket %s: %w",
				row.MessageNumber, channel, err)
		}
		result.Records = append(result.Records, usecase.MessageRecord{
			Event:       e,
			State:       usecase.MessageState(row.State),
			ReceivedAt:  fromTimestamptz(row.ReceivedAt),
			ProcessedAt: fromTimestamptz(row.ProcessedAt),
		})
	}
	return result, nil
}

func (s *Store) Get(ctx context.Context, channel rocket.Channel) (rocket.Snapshot, error) {
	row, err := s.queries.GetLaunchedRocket(ctx, channel.String())
	if errors.Is(err, pgx.ErrNoRows) {
		return rocket.Snapshot{}, usecase.ErrNotFound
	}
	if err != nil {
		return rocket.Snapshot{}, fmt.Errorf("get rocket %s: %w", channel, err)
	}
	return toSnapshot(row), nil
}

func (s *Store) List(ctx context.Context, opts usecase.ListOptions) ([]rocket.Snapshot, error) {
	rows, err := s.queries.ListLaunchedRockets(ctx, sqlcdb.ListLaunchedRocketsParams{
		Sort: string(opts.Sort),
		Dir:  string(opts.Order),
	})
	if err != nil {
		return nil, fmt.Errorf("list rockets: %w", err)
	}
	snapshots := make([]rocket.Snapshot, 0, len(rows))
	for _, row := range rows {
		snapshots = append(snapshots, toSnapshot(row))
	}
	return snapshots, nil
}

func toSnapshot(row sqlcdb.Rocket) rocket.Snapshot {
	return rocket.Snapshot{
		Channel:         rocket.Channel(row.Channel),
		Status:          rocket.Status(row.Status),
		Type:            rocket.RocketType(deref(row.Type)),
		Speed:           rocket.Speed(row.Speed),
		Mission:         rocket.Mission(deref(row.Mission)),
		ExplosionReason: rocket.ExplosionReason(deref(row.ExplosionReason)),
		LaunchedAt:      fromTimestamptz(row.LaunchedAt),
		UpdatedAt:       fromTimestamptz(row.UpdatedAt),
		LastApplied:     rocket.MessageNumber(row.LastApplied),
	}
}

func toSaveParams(s rocket.Snapshot) sqlcdb.SaveRocketParams {
	return sqlcdb.SaveRocketParams{
		Channel:         s.Channel.String(),
		Status:          string(s.Status),
		Type:            optional(string(s.Type)),
		Speed:           int64(s.Speed),
		Mission:         optional(string(s.Mission)),
		ExplosionReason: optional(string(s.ExplosionReason)),
		LaunchedAt:      toTimestamptz(s.LaunchedAt),
		UpdatedAt:       toTimestamptz(s.UpdatedAt),
		LastApplied:     int64(s.LastApplied),
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return new(s)
}

func fromTimestamptz(t pgtype.Timestamptz) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	return t.Time.UTC()
}

func toTimestamptz(t time.Time) pgtype.Timestamptz {
	if t.IsZero() {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t, Valid: true}
}
