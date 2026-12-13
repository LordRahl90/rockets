package persistence

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"rockets/internal/adapter/codec"
	"rockets/internal/adapter/persistence/sqlcdb"
	"rockets/internal/app"
	"rockets/internal/domain/rocket"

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

func (s *Store) Update(ctx context.Context, channel rocket.Channel, fn func(*rocket.Rocket) error) error {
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
	snapshot, err := toSnapshot(row)
	if err != nil {
		return err
	}
	r, err := rocket.Restore(snapshot)
	if err != nil {
		return fmt.Errorf("restore rocket %s: %w", channel, err)
	}

	if err := fn(r); err != nil {
		return err
	}

	params, err := toSaveParams(r.Snapshot())
	if err != nil {
		return err
	}
	if err := q.SaveRocket(ctx, params); err != nil {
		return fmt.Errorf("save rocket %s: %w", channel, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit rocket %s: %w", channel, err)
	}
	return nil
}

func (s *Store) Get(ctx context.Context, channel rocket.Channel) (rocket.Snapshot, error) {
	row, err := s.queries.GetLaunchedRocket(ctx, channel.String())
	if errors.Is(err, pgx.ErrNoRows) {
		return rocket.Snapshot{}, app.ErrNotFound
	}
	if err != nil {
		return rocket.Snapshot{}, fmt.Errorf("get rocket %s: %w", channel, err)
	}
	return toSnapshot(row)
}

func (s *Store) List(ctx context.Context, opts app.ListOptions) ([]rocket.Snapshot, error) {
	rows, err := s.queries.ListLaunchedRockets(ctx, sqlcdb.ListLaunchedRocketsParams{
		Sort: string(opts.Sort),
		Dir:  string(opts.Order),
	})
	if err != nil {
		return nil, fmt.Errorf("list rockets: %w", err)
	}
	snapshots := make([]rocket.Snapshot, 0, len(rows))
	for _, row := range rows {
		snapshot, err := toSnapshot(row)
		if err != nil {
			return nil, err
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots, nil
}

func toSnapshot(row sqlcdb.Rocket) (rocket.Snapshot, error) {
	pending, err := codec.DecodeList(row.Pending)
	if err != nil {
		return rocket.Snapshot{}, fmt.Errorf("decode pending messages of rocket %s: %w", row.Channel, err)
	}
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
		Pending:         pending,
	}, nil
}

func toSaveParams(s rocket.Snapshot) (sqlcdb.SaveRocketParams, error) {
	pending, err := codec.EncodeList(s.Pending)
	if err != nil {
		return sqlcdb.SaveRocketParams{}, fmt.Errorf("encode pending messages of rocket %s: %w", s.Channel, err)
	}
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
		Pending:         pending,
	}, nil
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
	return &s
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
