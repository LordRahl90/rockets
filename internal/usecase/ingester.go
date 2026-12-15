package usecase

import (
	"context"
	"fmt"
	"log/slog"

	"rockets/internal/domain/rocket"
)

type rocketStore interface {
	Update(ctx context.Context, channel rocket.Channel, fn func(*rocket.Rocket) (rocket.Result, error)) error
}

type Ingester struct {
	store rocketStore
}

func NewIngester(store rocketStore) *Ingester {
	return &Ingester{store: store}
}

func (i *Ingester) Receive(ctx context.Context, e rocket.Event) (rocket.Outcome, error) {
	meta := e.Meta()
	var result rocket.Result
	err := i.store.Update(ctx, meta.Channel, func(r *rocket.Rocket) (rocket.Result, error) {
		var recordErr error
		result, recordErr = r.Record(e)
		return result, recordErr
	})
	if err != nil {
		return 0, fmt.Errorf("record message %d for rocket %s: %w", meta.Number, meta.Channel, err)
	}
	for _, ignored := range result.Ignored {
		m := ignored.Event.Meta()
		slog.WarnContext(ctx, "message ignored: transition not allowed",
			"channel", m.Channel.String(),
			"messageNumber", uint64(m.Number),
			"messageType", string(ignored.Event.Kind()),
			"status", string(ignored.Status),
		)
	}
	return result.Outcome, nil
}
