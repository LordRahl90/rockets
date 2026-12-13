package telemetry

import (
	"context"
	"fmt"
	"time"

	"rockets/internal/domain/rocket"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

const instrumentationName = "rockets/internal/telemetry"

type receiver interface {
	Receive(ctx context.Context, e rocket.Event) (rocket.Outcome, error)
}

type Receiver struct {
	next     receiver
	tracer   trace.Tracer
	duration metric.Float64Histogram
	messages metric.Int64Counter
}

func NewReceiver(next receiver) (*Receiver, error) {
	meter := otel.Meter(instrumentationName)
	duration, err := meter.Float64Histogram("rockets.message.processing.duration",
		metric.WithUnit("s"),
		metric.WithDescription("Time to record a rocket message, from receiving the decoded event to committing it."),
		metric.WithExplicitBucketBoundaries(0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5),
	)
	if err != nil {
		return nil, fmt.Errorf("processing duration histogram: %w", err)
	}
	messages, err := meter.Int64Counter("rockets.messages",
		metric.WithUnit("{message}"),
		metric.WithDescription("Rocket messages received, by message type and outcome."),
	)
	if err != nil {
		return nil, fmt.Errorf("messages counter: %w", err)
	}
	return &Receiver{
		next:     next,
		tracer:   otel.Tracer(instrumentationName),
		duration: duration,
		messages: messages,
	}, nil
}

func (r *Receiver) Receive(ctx context.Context, e rocket.Event) (rocket.Outcome, error) {
	meta := e.Meta()
	ctx, span := r.tracer.Start(ctx, "rockets.receive", trace.WithAttributes(
		attribute.String("rockets.channel", meta.Channel.String()),
		attribute.Int64("rockets.message.number", int64(meta.Number)),
		attribute.String("rockets.message.type", string(e.Kind())),
	))
	defer span.End()

	start := time.Now()
	outcome, err := r.next.Receive(ctx, e)
	elapsed := time.Since(start).Seconds()

	result := outcome.String()
	if err != nil {
		result = "error"
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.SetAttributes(attribute.String("rockets.outcome", result))

	attrs := metric.WithAttributes(
		attribute.String("rockets.message.type", string(e.Kind())),
		attribute.String("rockets.outcome", result),
	)
	r.duration.Record(ctx, elapsed, attrs)
	r.messages.Add(ctx, 1, attrs)
	return outcome, err
}
