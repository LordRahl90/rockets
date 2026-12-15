package telemetry_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"rockets/internal/domain/rocket"
	"rockets/internal/telemetry"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type stubReceiver struct {
	outcome rocket.Outcome
	err     error
}

func (s stubReceiver) Receive(context.Context, rocket.Event) (rocket.Outcome, error) {
	return s.outcome, s.err
}

func event() rocket.Event {
	return rocket.SpeedIncreased{
		Metadata: rocket.Metadata{
			Channel: "193270a9-c9cf-404a-8f83-838e71d9ae67",
			Number:  2,
			Time:    time.Date(2026, 12, 13, 6, 42, 0, 0, time.UTC),
		},
		By: 100,
	}
}

func instrument(t *testing.T) (*sdkmetric.ManualReader, *tracetest.SpanRecorder) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	spans := tracetest.NewSpanRecorder()
	previousMeter, previousTracer := otel.GetMeterProvider(), otel.GetTracerProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	t.Cleanup(func() {
		otel.SetMeterProvider(previousMeter)
		otel.SetTracerProvider(previousTracer)
	})
	return reader, spans
}

func TestReceiverRecordsOutcomeDurationAndSpan(t *testing.T) {
	reader, spans := instrument(t)
	r, err := telemetry.NewReceiver(stubReceiver{outcome: rocket.OutcomeApplied})
	if err != nil {
		t.Fatal(err)
	}

	outcome, err := r.Receive(context.Background(), event())

	if err != nil || outcome != rocket.OutcomeApplied {
		t.Fatalf("Receive = %s, %v; want applied, nil", outcome, err)
	}
	assertMetrics(t, reader, "applied")
	ended := spans.Ended()
	if len(ended) != 1 || ended[0].Name() != "rockets.receive" || ended[0].Status().Code == codes.Error {
		t.Fatalf("spans = %+v, want one successful rockets.receive span", ended)
	}
}

func TestReceiverRecordsFailures(t *testing.T) {
	reader, spans := instrument(t)
	storeErr := errors.New("database unavailable")
	r, err := telemetry.NewReceiver(stubReceiver{err: storeErr})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := r.Receive(context.Background(), event()); !errors.Is(err, storeErr) {
		t.Fatalf("err = %v, want %v", err, storeErr)
	}
	assertMetrics(t, reader, "error")
	if ended := spans.Ended(); len(ended) != 1 || ended[0].Status().Code != codes.Error {
		t.Fatalf("spans = %+v, want one errored span", ended)
	}
}

func assertMetrics(t *testing.T, reader *sdkmetric.ManualReader, outcome string) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	want := attribute.NewSet(
		attribute.String("rockets.message.type", string(rocket.KindSpeedIncreased)),
		attribute.String("rockets.outcome", outcome),
	)

	found := map[string]bool{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Histogram[float64]:
				for _, p := range data.DataPoints {
					found[m.Name] = found[m.Name] || (p.Attributes.Equals(&want) && p.Count == 1)
				}
			case metricdata.Sum[int64]:
				for _, p := range data.DataPoints {
					found[m.Name] = found[m.Name] || (p.Attributes.Equals(&want) && p.Value == 1)
				}
			}
		}
	}
	for _, name := range []string{"rockets.message.processing.duration", "rockets.messages"} {
		if !found[name] {
			t.Errorf("metric %s with outcome %q not recorded; got %+v", name, outcome, rm.ScopeMetrics)
		}
	}
}
