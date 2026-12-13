package codec_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"rockets/internal/adapter/codec"
	"rockets/internal/domain/rocket"
)

const (
	launchedSample       = `{"metadata":{"channel":"467cbde6-01a1-5883-b6df-9bb52c2a468d","messageNumber":1,"messageType":"RocketLaunched","messageTime":"2026-12-13T06:42:25.654021466Z"},"message":{"type":"Thor-Agena","launchSpeed":500,"mission":"SKYLAB"}}`
	speedIncreasedSample = `{"metadata":{"channel":"467cbde6-01a1-5883-b6df-9bb52c2a468d","messageNumber":2,"messageType":"RocketSpeedIncreased","messageTime":"2026-12-13T06:42:26.609052175Z"},"message":{"by":5000}}`
	speedDecreasedSample = `{"metadata":{"channel":"94d2d901-8dbc-5fa1-8b49-7c50972e76a1","messageNumber":3,"messageType":"RocketSpeedDecreased","messageTime":"2026-12-13T06:42:26.909004342Z"},"message":{"by":1500}}`
	missionChangedSample = `{"metadata":{"channel":"0e9e9df5-38fd-52e2-916f-c858b9eb4ea5","messageNumber":2,"messageType":"RocketMissionChanged","messageTime":"2026-12-13T06:42:26.959055758Z"},"message":{"newMission":"APOLLO_SOYUZ"}}`
	explodedSample       = `{"metadata":{"channel":"0e9e9df5-38fd-52e2-916f-c858b9eb4ea5","messageNumber":4,"messageType":"RocketExploded","messageTime":"2026-12-13T06:42:27.012345678Z"},"message":{"reason":"PRESSURE_VESSEL_FAILURE"}}`
)

func meta(t *testing.T, channel string, number uint64, at string) rocket.Metadata {
	t.Helper()
	ts, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		t.Fatal(err)
	}
	return rocket.Metadata{Channel: rocket.Channel(channel), Number: rocket.MessageNumber(number), Time: ts}
}

func assertSameEvent(t *testing.T, got, want rocket.Event) {
	t.Helper()
	if got.Kind() != want.Kind() {
		t.Fatalf("kind = %s, want %s", got.Kind(), want.Kind())
	}
	gm, wm := got.Meta(), want.Meta()
	if gm.Channel != wm.Channel || gm.Number != wm.Number || !gm.Time.Equal(wm.Time) {
		t.Errorf("metadata = %+v, want %+v", gm, wm)
	}
	gm.Time, wm.Time = time.Time{}, time.Time{}
	if withMeta(got, gm) != withMeta(want, wm) {
		t.Errorf("event = %+v, want %+v", got, want)
	}
}

func withMeta(e rocket.Event, m rocket.Metadata) rocket.Event {
	switch ev := e.(type) {
	case rocket.Launched:
		ev.Metadata = m
		return ev
	case rocket.SpeedIncreased:
		ev.Metadata = m
		return ev
	case rocket.SpeedDecreased:
		ev.Metadata = m
		return ev
	case rocket.MissionChanged:
		ev.Metadata = m
		return ev
	case rocket.Exploded:
		ev.Metadata = m
		return ev
	default:
		return e
	}
}

func TestDecodeSamples(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    rocket.Event
	}{
		{
			name:    "launched",
			payload: launchedSample,
			want: rocket.Launched{
				Metadata:    meta(t, "467cbde6-01a1-5883-b6df-9bb52c2a468d", 1, "2026-12-13T06:42:25.654021466Z"),
				Type:        "Thor-Agena",
				LaunchSpeed: 500,
				Mission:     "SKYLAB",
			},
		},
		{
			name:    "speed increased",
			payload: speedIncreasedSample,
			want: rocket.SpeedIncreased{
				Metadata: meta(t, "467cbde6-01a1-5883-b6df-9bb52c2a468d", 2, "2026-12-13T06:42:26.609052175Z"),
				By:       5000,
			},
		},
		{
			name:    "speed decreased",
			payload: speedDecreasedSample,
			want: rocket.SpeedDecreased{
				Metadata: meta(t, "94d2d901-8dbc-5fa1-8b49-7c50972e76a1", 3, "2026-12-13T06:42:26.909004342Z"),
				By:       1500,
			},
		},
		{
			name:    "mission changed",
			payload: missionChangedSample,
			want: rocket.MissionChanged{
				Metadata:   meta(t, "0e9e9df5-38fd-52e2-916f-c858b9eb4ea5", 2, "2026-12-13T06:42:26.959055758Z"),
				NewMission: "APOLLO_SOYUZ",
			},
		},
		{
			name:    "exploded",
			payload: explodedSample,
			want: rocket.Exploded{
				Metadata: meta(t, "0e9e9df5-38fd-52e2-916f-c858b9eb4ea5", 4, "2026-12-13T06:42:27.012345678Z"),
				Reason:   "PRESSURE_VESSEL_FAILURE",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := codec.Decode([]byte(tt.payload))
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			assertSameEvent(t, got, tt.want)
		})
	}
}

func TestDecodeNormalizesChannel(t *testing.T) {
	payload := strings.Replace(speedIncreasedSample, "467cbde6-01a1-5883-b6df-9bb52c2a468d", "467CBDE6-01A1-5883-B6DF-9BB52C2A468D", 1)

	got, err := codec.Decode([]byte(payload))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Meta().Channel != "467cbde6-01a1-5883-b6df-9bb52c2a468d" {
		t.Errorf("channel = %q, want lower case", got.Meta().Channel)
	}
}

func samples() []string {
	return []string{launchedSample, speedIncreasedSample, speedDecreasedSample, missionChangedSample, explodedSample}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	for _, sample := range samples() {
		original, err := codec.Decode([]byte(sample))
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		t.Run(string(original.Kind()), func(t *testing.T) {
			data, err := codec.Encode(original)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			decoded, err := codec.Decode(data)
			if err != nil {
				t.Fatalf("Decode encoded: %v", err)
			}
			assertSameEvent(t, decoded, original)
		})
	}
}

func TestEncodeDecodeListRoundTrip(t *testing.T) {
	events := make([]rocket.Event, 0, len(samples()))
	for _, sample := range samples() {
		e, err := codec.Decode([]byte(sample))
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		events = append(events, e)
	}

	data, err := codec.EncodeList(events)
	if err != nil {
		t.Fatalf("EncodeList: %v", err)
	}
	decoded, err := codec.DecodeList(data)
	if err != nil {
		t.Fatalf("DecodeList: %v", err)
	}
	if len(decoded) != len(events) {
		t.Fatalf("decoded %d events, want %d", len(decoded), len(events))
	}
	for i := range events {
		assertSameEvent(t, decoded[i], events[i])
	}
}

func TestEncodeDecodeEmptyList(t *testing.T) {
	data, err := codec.EncodeList(nil)
	if err != nil {
		t.Fatalf("EncodeList: %v", err)
	}
	decoded, err := codec.DecodeList(data)
	if err != nil {
		t.Fatalf("DecodeList: %v", err)
	}
	if len(decoded) != 0 {
		t.Errorf("decoded %d events, want 0", len(decoded))
	}
}

func TestDecodeListRejectsMalformedJSON(t *testing.T) {
	if _, err := codec.DecodeList([]byte(`[{`)); !errors.Is(err, codec.ErrInvalidMessage) {
		t.Errorf("err = %v, want ErrInvalidMessage", err)
	}
}

func TestDecodeErrors(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    error
	}{
		{"missing metadata", `{"message":{"by":5000}}`, codec.ErrInvalidMessage},
		{"null metadata", `{"metadata":null,"message":{"by":5000}}`, codec.ErrInvalidMessage},
		{"missing message", `{"metadata":{"channel":"467cbde6-01a1-5883-b6df-9bb52c2a468d","messageNumber":2,"messageType":"RocketSpeedIncreased","messageTime":"2026-12-13T06:42:26.609052175Z"}}`, codec.ErrInvalidMessage},
		{"null message", strings.Replace(speedIncreasedSample, `{"by":5000}`, `null`, 1), codec.ErrInvalidMessage},
		{"unknown message type", strings.Replace(speedIncreasedSample, "RocketSpeedIncreased", "RocketLanded", 1), codec.ErrUnknownMessageType},
		{"invalid channel", strings.Replace(speedIncreasedSample, "467cbde6-01a1-5883-b6df-9bb52c2a468d", "467cbde6", 1), codec.ErrInvalidMessage},
		{"message number zero", strings.Replace(speedIncreasedSample, `"messageNumber":2`, `"messageNumber":0`, 1), codec.ErrInvalidMessage},
		{"missing message time", strings.Replace(speedIncreasedSample, `,"messageTime":"2026-12-13T06:42:26.609052175Z"`, "", 1), codec.ErrInvalidMessage},
		{"missing launchSpeed", strings.Replace(launchedSample, `"launchSpeed":500,`, "", 1), codec.ErrInvalidMessage},
		{"negative launchSpeed", strings.Replace(launchedSample, `"launchSpeed":500`, `"launchSpeed":-1`, 1), codec.ErrInvalidMessage},
		{"empty type", strings.Replace(launchedSample, `"type":"Thor-Agena"`, `"type":""`, 1), codec.ErrInvalidMessage},
		{"missing by", strings.Replace(speedIncreasedSample, `{"by":5000}`, `{}`, 1), codec.ErrInvalidMessage},
		{"negative by", strings.Replace(speedDecreasedSample, `{"by":1500}`, `{"by":-1500}`, 1), codec.ErrInvalidMessage},
		{"empty launch mission", strings.Replace(launchedSample, `"mission":"SKYLAB"`, `"mission":""`, 1), codec.ErrInvalidMessage},
		{"empty new mission", strings.Replace(missionChangedSample, `"APOLLO_SOYUZ"`, `"  "`, 1), codec.ErrInvalidMessage},
		{"empty reason", strings.Replace(explodedSample, `"PRESSURE_VESSEL_FAILURE"`, `""`, 1), codec.ErrInvalidMessage},
		{"wrong payload type", strings.Replace(speedIncreasedSample, `{"by":5000}`, `{"by":"fast"}`, 1), codec.ErrInvalidMessage},
		{"malformed json", `{"metadata":{"channel":`, codec.ErrInvalidMessage},
		{"empty body", ``, codec.ErrInvalidMessage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := codec.Decode([]byte(tt.payload))
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if got != nil {
				t.Errorf("event = %v, want nil", got)
			}
		})
	}
}

func TestDecodeErrorKeepsDomainCause(t *testing.T) {
	_, err := codec.Decode([]byte(strings.Replace(speedDecreasedSample, `{"by":1500}`, `{"by":-1500}`, 1)))
	if !errors.Is(err, rocket.ErrInvalidSpeed) {
		t.Errorf("err = %v, want it to wrap rocket.ErrInvalidSpeed", err)
	}
}
