package codec

import (
	"strings"
	"testing"
	"time"

	"rockets/internal/domain/rocket"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	launchedSample       = `{"metadata":{"channel":"467cbde6-01a1-5883-b6df-9bb52c2a468d","messageNumber":1,"messageType":"RocketLaunched","messageTime":"2026-12-13T06:42:25.654021466Z"},"message":{"type":"Thor-Agena","launchSpeed":500,"mission":"SKYLAB"}}`
	speedIncreasedSample = `{"metadata":{"channel":"467cbde6-01a1-5883-b6df-9bb52c2a468d","messageNumber":2,"messageType":"RocketSpeedIncreased","messageTime":"2026-12-13T06:42:26.609052175Z"},"message":{"by":5000}}`
	speedDecreasedSample = `{"metadata":{"channel":"94d2d901-8dbc-5fa1-8b49-7c50972e76a1","messageNumber":3,"messageType":"RocketSpeedDecreased","messageTime":"2026-12-13T06:42:26.909004342Z"},"message":{"by":1500}}`
	missionChangedSample = `{"metadata":{"channel":"0e9e9df5-38fd-52e2-916f-c858b9eb4ea5","messageNumber":2,"messageType":"RocketMissionChanged","messageTime":"2026-12-13T06:42:26.959055758Z"},"message":{"newMission":"APOLLO_SOYUZ"}}`
	explodedSample       = `{"metadata":{"channel":"0e9e9df5-38fd-52e2-916f-c858b9eb4ea5","messageNumber":4,"messageType":"RocketExploded","messageTime":"2026-12-13T06:42:27.012345678Z"},"message":{"reason":"PRESSURE_VESSEL_FAILURE"}}`
)

func TestDecodeSamples(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    rocket.Event
	}{
		{
			"launched",
			launchedSample,
			rocket.Launched{
				Metadata:    sampleMeta(t, "467cbde6-01a1-5883-b6df-9bb52c2a468d", 1, "2026-12-13T06:42:25.654021466Z"),
				Type:        "Thor-Agena",
				LaunchSpeed: 500,
				Mission:     "SKYLAB",
			},
		},
		{
			"speed increased",
			speedIncreasedSample,
			rocket.SpeedIncreased{
				Metadata: sampleMeta(t, "467cbde6-01a1-5883-b6df-9bb52c2a468d", 2, "2026-12-13T06:42:26.609052175Z"),
				By:       5000,
			},
		},
		{
			"speed decreased",
			speedDecreasedSample,
			rocket.SpeedDecreased{
				Metadata: sampleMeta(t, "94d2d901-8dbc-5fa1-8b49-7c50972e76a1", 3, "2026-12-13T06:42:26.909004342Z"),
				By:       1500,
			},
		},
		{
			"mission changed",
			missionChangedSample,
			rocket.MissionChanged{
				Metadata:   sampleMeta(t, "0e9e9df5-38fd-52e2-916f-c858b9eb4ea5", 2, "2026-12-13T06:42:26.959055758Z"),
				NewMission: "APOLLO_SOYUZ",
			},
		},
		{
			"exploded",
			explodedSample,
			rocket.Exploded{
				Metadata: sampleMeta(t, "0e9e9df5-38fd-52e2-916f-c858b9eb4ea5", 4, "2026-12-13T06:42:27.012345678Z"),
				Reason:   "PRESSURE_VESSEL_FAILURE",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Decode([]byte(tt.payload))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDecodeNormalizesChannel(t *testing.T) {
	payload := strings.Replace(
		speedIncreasedSample,
		"467cbde6-01a1-5883-b6df-9bb52c2a468d",
		"467CBDE6-01A1-5883-B6DF-9BB52C2A468D",
		1,
	)

	want := rocket.SpeedIncreased{
		Metadata: sampleMeta(t, "467cbde6-01a1-5883-b6df-9bb52c2a468d", 2, "2026-12-13T06:42:26.609052175Z"),
		By:       5000,
	}

	got, err := Decode([]byte(payload))
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	tests := []struct {
		name  string
		event rocket.Event
	}{
		{
			"launched",
			rocket.Launched{
				Metadata:    sampleMeta(t, "467cbde6-01a1-5883-b6df-9bb52c2a468d", 1, "2026-12-13T06:42:25.654021466Z"),
				Type:        "Thor-Agena",
				LaunchSpeed: 500,
				Mission:     "SKYLAB",
			},
		},
		{
			"speed increased",
			rocket.SpeedIncreased{
				Metadata: sampleMeta(t, "467cbde6-01a1-5883-b6df-9bb52c2a468d", 2, "2026-12-13T06:42:26.609052175Z"),
				By:       5000,
			},
		},
		{
			"speed decreased",
			rocket.SpeedDecreased{
				Metadata: sampleMeta(t, "94d2d901-8dbc-5fa1-8b49-7c50972e76a1", 3, "2026-12-13T06:42:26.909004342Z"),
				By:       1500,
			},
		},
		{
			"mission changed",
			rocket.MissionChanged{
				Metadata:   sampleMeta(t, "0e9e9df5-38fd-52e2-916f-c858b9eb4ea5", 2, "2026-12-13T06:42:26.959055758Z"),
				NewMission: "APOLLO_SOYUZ",
			},
		},
		{
			"exploded",
			rocket.Exploded{
				Metadata: sampleMeta(t, "0e9e9df5-38fd-52e2-916f-c858b9eb4ea5", 4, "2026-12-13T06:42:27.012345678Z"),
				Reason:   "PRESSURE_VESSEL_FAILURE",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := Encode(tt.event)
			require.NoError(t, err)

			got, err := Decode(data)
			require.NoError(t, err)
			assert.Equal(t, tt.event, got)
		})
	}
}

func TestDecodeErrors(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    error
	}{
		{
			"missing metadata",
			`{"message":{"by":5000}}`,
			ErrInvalidMessage,
		},
		{
			"null metadata",
			`{"metadata":null,"message":{"by":5000}}`,
			ErrInvalidMessage,
		},
		{
			"missing message",
			`{"metadata":{"channel":"467cbde6-01a1-5883-b6df-9bb52c2a468d","messageNumber":2,"messageType":"RocketSpeedIncreased","messageTime":"2026-12-13T06:42:26.609052175Z"}}`,
			ErrInvalidMessage,
		},
		{
			"null message",
			strings.Replace(speedIncreasedSample, `{"by":5000}`, `null`, 1),
			ErrInvalidMessage,
		},
		{
			"unknown message type",
			strings.Replace(speedIncreasedSample, "RocketSpeedIncreased", "RocketLanded", 1),
			ErrUnknownMessageType,
		},
		{
			"invalid channel",
			strings.Replace(speedIncreasedSample, "467cbde6-01a1-5883-b6df-9bb52c2a468d", "467cbde6", 1),
			ErrInvalidMessage,
		},
		{
			"message number zero",
			strings.Replace(speedIncreasedSample, `"messageNumber":2`, `"messageNumber":0`, 1),
			ErrInvalidMessage,
		},
		{
			"missing message time",
			strings.Replace(speedIncreasedSample, `,"messageTime":"2026-12-13T06:42:26.609052175Z"`, "", 1),
			ErrInvalidMessage,
		},
		{
			"missing launchSpeed",
			strings.Replace(launchedSample, `"launchSpeed":500,`, "", 1),
			ErrInvalidMessage,
		},
		{
			"negative launchSpeed",
			strings.Replace(launchedSample, `"launchSpeed":500`, `"launchSpeed":-1`, 1),
			ErrInvalidMessage,
		},
		{
			"empty type",
			strings.Replace(launchedSample, `"type":"Thor-Agena"`, `"type":""`, 1),
			ErrInvalidMessage,
		},
		{
			"missing by",
			strings.Replace(speedIncreasedSample, `{"by":5000}`, `{}`, 1),
			ErrInvalidMessage,
		},
		{
			"negative by",
			strings.Replace(speedDecreasedSample, `{"by":1500}`, `{"by":-1500}`, 1),
			ErrInvalidMessage,
		},
		{
			"empty launch mission",
			strings.Replace(launchedSample, `"mission":"SKYLAB"`, `"mission":""`, 1),
			ErrInvalidMessage,
		},
		{
			"empty new mission",
			strings.Replace(missionChangedSample, `"APOLLO_SOYUZ"`, `"  "`, 1),
			ErrInvalidMessage,
		},
		{
			"empty reason",
			strings.Replace(explodedSample, `"PRESSURE_VESSEL_FAILURE"`, `""`, 1),
			ErrInvalidMessage,
		},
		{
			"wrong payload type",
			strings.Replace(speedIncreasedSample, `{"by":5000}`, `{"by":"fast"}`, 1),
			ErrInvalidMessage,
		},
		{
			"malformed json",
			`{"metadata":{"channel":`,
			ErrInvalidMessage,
		},
		{
			"empty body",
			``,
			ErrInvalidMessage,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Decode([]byte(tt.payload))
			require.ErrorIs(t, err, tt.want)
			assert.Nil(t, got)
		})
	}
}

func TestDecodeErrorKeepsDomainCause(t *testing.T) {
	got, err := Decode([]byte(strings.Replace(speedDecreasedSample, `{"by":1500}`, `{"by":-1500}`, 1)))
	require.ErrorIs(t, err, rocket.ErrInvalidSpeed)
	assert.Nil(t, got)
}

func sampleMeta(t *testing.T, channel string, number uint64, at string) rocket.Metadata {
	t.Helper()
	ts, err := time.Parse(time.RFC3339Nano, at)
	require.NoError(t, err)
	return rocket.Metadata{
		Channel: rocket.Channel(channel),
		Number:  rocket.MessageNumber(number),
		Time:    ts,
	}
}
