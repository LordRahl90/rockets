package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"rockets/internal/domain/rocket"
	"rockets/internal/usecase"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	channel         = "467cbde6-01a1-5883-b6df-9bb52c2a468d"
	explodedChannel = "94d2d901-8dbc-5fa1-8b49-7c50972e76a1"
)

var (
	sentAt     = time.Date(2026, 12, 13, 6, 42, 25, 654021466, time.UTC)
	launchedAt = time.Date(2026, 12, 13, 6, 42, 25, 654021466, time.UTC)
	updatedAt  = time.Date(2026, 12, 13, 6, 42, 26, 609052175, time.UTC)
	receivedAt = time.Date(2026, 12, 13, 6, 42, 27, 0, time.UTC)
)

func TestReceiveMessageAccepted(t *testing.T) {
	tests := []struct {
		name         string
		receiver     *fakeReceiver
		body         string
		want         messageResponse
		wantReceived []rocket.Event
	}{
		{
			"launched",
			&fakeReceiver{
				outcome: rocket.OutcomeApplied,
			},
			message("RocketLaunched", `{"type":"Thor-Agena","launchSpeed":500,"mission":"SKYLAB"}`),
			messageResponse{
				Outcome: "applied",
			},
			[]rocket.Event{
				rocket.Launched{
					Metadata:    sent(),
					Type:        "Thor-Agena",
					LaunchSpeed: 500,
					Mission:     "SKYLAB",
				},
			},
		},
		{
			"speed increased",
			&fakeReceiver{
				outcome: rocket.OutcomeBuffered,
			},
			message("RocketSpeedIncreased", `{"by":5000}`),
			messageResponse{
				Outcome: "buffered",
			},
			[]rocket.Event{
				rocket.SpeedIncreased{
					Metadata: sent(),
					By:       5000,
				},
			},
		},
		{
			"speed decreased",
			&fakeReceiver{
				outcome: rocket.OutcomeDuplicate,
			},
			message("RocketSpeedDecreased", `{"by":1500}`),
			messageResponse{
				Outcome: "duplicate",
			},
			[]rocket.Event{
				rocket.SpeedDecreased{
					Metadata: sent(),
					By:       1500,
				},
			},
		},
		{
			"mission changed",
			&fakeReceiver{
				outcome: rocket.OutcomeIgnored,
			},
			message("RocketMissionChanged", `{"newMission":"APOLLO_SOYUZ"}`),
			messageResponse{
				Outcome: "ignored",
			},
			[]rocket.Event{
				rocket.MissionChanged{
					Metadata:   sent(),
					NewMission: "APOLLO_SOYUZ",
				},
			},
		},
		{
			"exploded",
			&fakeReceiver{
				outcome: rocket.OutcomeApplied,
			},
			message("RocketExploded", `{"reason":"PRESSURE_VESSEL_FAILURE"}`),
			messageResponse{
				Outcome: "applied",
			},
			[]rocket.Event{
				rocket.Exploded{
					Metadata: sent(),
					Reason:   "PRESSURE_VESSEL_FAILURE",
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, tt.receiver, nil, http.MethodPost, "/messages", tt.body)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

			var got messageResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantReceived, tt.receiver.received)
		})
	}
}

func TestReceiveMessageRejected(t *testing.T) {
	tests := []struct {
		name     string
		receiver *fakeReceiver
		body     string
		want     errorResponse
	}{
		{
			"missing metadata",
			&fakeReceiver{},
			`{"message":{"by":1}}`,
			errorResponse{
				Error: "invalid message: missing metadata",
			},
		},
		{
			"unknown message type",
			&fakeReceiver{},
			message("RocketLanded", `{"by":1}`),
			errorResponse{
				Error: `unknown message type: "RocketLanded"`,
			},
		},
		{
			"malformed json",
			&fakeReceiver{},
			`{"metadata":`,
			errorResponse{
				Error: "invalid message: unexpected end of JSON input",
			},
		},
		{
			"invalid channel",
			&fakeReceiver{},
			strings.Replace(message("RocketSpeedIncreased", `{"by":1}`), channel, "not-a-uuid", 1),
			errorResponse{
				Error: `invalid message: invalid channel: "not-a-uuid"`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, tt.receiver, nil, http.MethodPost, "/messages", tt.body)
			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

			var got errorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, tt.want, got)
			assert.Empty(t, tt.receiver.received)
		})
	}
}

func TestReceiveMessageTooLarge(t *testing.T) {
	body := message("RocketMissionChanged", `{"newMission":"`+strings.Repeat("A", 2<<20)+`"}`)
	r := &fakeReceiver{}

	rec := serve(t, r, nil, http.MethodPost, "/messages", body)
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)

	var got errorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, errorResponse{
		Error: "http: request body too large",
	}, got)
	assert.Empty(t, r.received)
}

func TestReceiveMessageStoreFailure(t *testing.T) {
	r := &fakeReceiver{
		err: errors.New("database down"),
	}

	rec := serve(t, r, nil, http.MethodPost, "/messages", message("RocketSpeedIncreased", `{"by":1}`))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)

	var got errorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, errorResponse{
		Error: "message could not be stored, retry later",
	}, got)
}

func TestListRocketsOptions(t *testing.T) {
	tests := []struct {
		name    string
		queries *fakeQueries
		query   string
		want    usecase.ListOptions
	}{
		{
			"defaults",
			&fakeQueries{},
			"",
			usecase.ListOptions{
				Sort:  usecase.SortByChannel,
				Order: usecase.Ascending,
			},
		},
		{
			"speed desc",
			&fakeQueries{},
			"?sort=speed&order=desc",
			usecase.ListOptions{
				Sort:  usecase.SortBySpeed,
				Order: usecase.Descending,
			},
		},
		{
			"launchedAt asc",
			&fakeQueries{},
			"?sort=launchedAt&order=asc",
			usecase.ListOptions{
				Sort:  usecase.SortByLaunchedAt,
				Order: usecase.Ascending,
			},
		},
		{
			"mission only",
			&fakeQueries{},
			"?sort=mission",
			usecase.ListOptions{
				Sort:  usecase.SortByMission,
				Order: usecase.Ascending,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, nil, tt.queries, http.MethodGet, "/rockets"+tt.query, "")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

			assert.Equal(t, tt.want, tt.queries.gotOpts)
		})
	}
}

func TestListRocketsInvalidQuery(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  errorResponse
	}{
		{
			"unknown sort field",
			"?sort=altitude",
			errorResponse{
				Error: `invalid sort field: "altitude"`,
			},
		},
		{
			"unknown sort order",
			"?order=sideways",
			errorResponse{
				Error: `invalid sort order: "sideways"`,
			},
		},
		{
			"upper case sort order",
			"?sort=speed&order=DESC",
			errorResponse{
				Error: `invalid sort order: "DESC"`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, nil, nil, http.MethodGet, "/rockets"+tt.query, "")
			require.Equal(t, http.StatusBadRequest, rec.Code)

			var got errorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestListRockets(t *testing.T) {
	tests := []struct {
		name    string
		queries *fakeQueries
		want    []rocketResponse
	}{
		{
			"empty",
			&fakeQueries{},
			[]rocketResponse{},
		},
		{
			"in flight and exploded",
			&fakeQueries{
				snapshots: []rocket.Snapshot{
					inFlight(),
					exploded(),
				},
			},
			[]rocketResponse{
				{
					Channel:           channel,
					Type:              "Thor-Agena",
					Speed:             5500,
					Mission:           "SKYLAB",
					Status:            "IN_FLIGHT",
					LaunchedAt:        launchedAt,
					UpdatedAt:         updatedAt,
					LastMessageNumber: 2,
				},
				{
					Channel:           explodedChannel,
					Type:              "Thor-Agena",
					Speed:             5500,
					Mission:           "SKYLAB",
					Status:            "EXPLODED",
					ExplosionReason:   "PRESSURE_VESSEL_FAILURE",
					LaunchedAt:        launchedAt,
					UpdatedAt:         updatedAt,
					LastMessageNumber: 2,
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, nil, tt.queries, http.MethodGet, "/rockets", "")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

			var got []rocketResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestListRocketsStoreFailure(t *testing.T) {
	rec := serve(t, nil, &fakeQueries{
		err: errors.New("database down"),
	}, http.MethodGet, "/rockets", "")
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)

	var got errorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, errorResponse{
		Error: "rockets could not be loaded, retry later",
	}, got)
}

func TestGetRocket(t *testing.T) {
	q := &fakeQueries{
		snapshot: inFlight(),
	}
	want := rocketResponse{
		Channel:           channel,
		Type:              "Thor-Agena",
		Speed:             5500,
		Mission:           "SKYLAB",
		Status:            "IN_FLIGHT",
		LaunchedAt:        launchedAt,
		UpdatedAt:         updatedAt,
		LastMessageNumber: 2,
	}

	rec := serve(t, nil, q, http.MethodGet, "/rockets/"+strings.ToUpper(channel), "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var got rocketResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, want, got)
	assert.Equal(t, rocket.Channel(channel), q.gotGet)
}

func TestGetRocketErrors(t *testing.T) {
	tests := []struct {
		name    string
		queries *fakeQueries
		path    string
		status  int
		want    errorResponse
	}{
		{
			"not found",
			&fakeQueries{
				err: usecase.ErrNotFound,
			},
			"/rockets/" + channel,
			http.StatusNotFound,
			errorResponse{
				Error: "rocket not found",
			},
		},
		{
			"invalid channel",
			&fakeQueries{},
			"/rockets/not-a-uuid",
			http.StatusBadRequest,
			errorResponse{
				Error: `invalid channel: "not-a-uuid"`,
			},
		},
		{
			"store failure",
			&fakeQueries{
				err: errors.New("database down"),
			},
			"/rockets/" + channel,
			http.StatusServiceUnavailable,
			errorResponse{
				Error: "rocket could not be loaded, retry later",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, nil, tt.queries, http.MethodGet, tt.path, "")
			require.Equal(t, tt.status, rec.Code)

			var got errorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestListRocketMessages(t *testing.T) {
	processedAt := receivedAt
	q := &fakeQueries{
		total: 2,
		messages: []usecase.MessageRecord{
			{
				Event: rocket.SpeedIncreased{
					Metadata: rocket.Metadata{
						Channel: channel,
						Number:  2,
						Time:    updatedAt,
					},
					By: 3000,
				},
				State:       usecase.MessageApplied,
				ReceivedAt:  receivedAt,
				ProcessedAt: receivedAt,
			},
			{
				Event: rocket.MissionChanged{
					Metadata: rocket.Metadata{
						Channel: channel,
						Number:  4,
						Time:    receivedAt,
					},
					NewMission: "SHUTTLE_MIR",
				},
				State:      usecase.MessagePending,
				ReceivedAt: receivedAt,
			},
		},
	}
	want := rocketMessagesResponse{
		Metadata: pageMetadata{
			Page:         1,
			PageSize:     100,
			TotalRecords: 2,
			TotalPages:   1,
		},
		Data: []rocketMessageResponse{
			{
				MessageNumber: 2,
				MessageType:   "RocketSpeedIncreased",
				MessageTime:   updatedAt,
				Message:       json.RawMessage(`{"by":3000}`),
				State:         "applied",
				ReceivedAt:    receivedAt,
				ProcessedAt:   &processedAt,
			},
			{
				MessageNumber: 4,
				MessageType:   "RocketMissionChanged",
				MessageTime:   receivedAt,
				Message:       json.RawMessage(`{"newMission":"SHUTTLE_MIR"}`),
				State:         "pending",
				ReceivedAt:    receivedAt,
			},
		},
	}

	rec := serve(t, nil, q, http.MethodGet, "/rockets/"+channel+"/messages", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var got rocketMessagesResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, want, got)
	assert.Equal(t, usecase.Page{
		Number: 1,
		Size:   100,
	}, q.gotPage)
}

func TestListRocketMessagesPages(t *testing.T) {
	tests := []struct {
		name     string
		queries  *fakeQueries
		query    string
		wantPage usecase.Page
		want     rocketMessagesResponse
	}{
		{
			"explicit page and limit",
			&fakeQueries{
				total: 250,
			},
			"?page=3&limit=50",
			usecase.Page{
				Number: 3,
				Size:   50,
			},
			rocketMessagesResponse{
				Metadata: pageMetadata{
					Page:         3,
					PageSize:     50,
					TotalRecords: 250,
					TotalPages:   5,
				},
				Data: []rocketMessageResponse{},
			},
		},
		{
			"zero values use defaults",
			&fakeQueries{
				total: 0,
			},
			"?page=0&limit=0",
			usecase.Page{
				Number: 1,
				Size:   100,
			},
			rocketMessagesResponse{
				Metadata: pageMetadata{
					Page:     1,
					PageSize: 100,
				},
				Data: []rocketMessageResponse{},
			},
		},
		{
			"not numbers use defaults",
			&fakeQueries{
				total: 0,
			},
			"?page=abc&limit=all",
			usecase.Page{
				Number: 1,
				Size:   100,
			},
			rocketMessagesResponse{
				Metadata: pageMetadata{
					Page:     1,
					PageSize: 100,
				},
				Data: []rocketMessageResponse{},
			},
		},
		{
			"negative values use defaults",
			&fakeQueries{
				total: 0,
			},
			"?page=-3&limit=-1",
			usecase.Page{
				Number: 1,
				Size:   100,
			},
			rocketMessagesResponse{
				Metadata: pageMetadata{
					Page:     1,
					PageSize: 100,
				},
				Data: []rocketMessageResponse{},
			},
		},
		{
			"limit over max is capped",
			&fakeQueries{
				total: 0,
			},
			"?page=2&limit=500",
			usecase.Page{
				Number: 2,
				Size:   100,
			},
			rocketMessagesResponse{
				Metadata: pageMetadata{
					Page:     2,
					PageSize: 100,
				},
				Data: []rocketMessageResponse{},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, nil, tt.queries, http.MethodGet, "/rockets/"+channel+"/messages"+tt.query, "")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

			var got rocketMessagesResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantPage, tt.queries.gotPage)
		})
	}
}

func TestListRocketMessagesErrors(t *testing.T) {
	tests := []struct {
		name    string
		queries *fakeQueries
		target  string
		status  int
		want    errorResponse
	}{
		{
			"invalid channel",
			&fakeQueries{},
			"/rockets/not-a-uuid/messages",
			http.StatusBadRequest,
			errorResponse{
				Error: `invalid channel: "not-a-uuid"`,
			},
		},
		{
			"unknown rocket",
			&fakeQueries{
				err: usecase.ErrNotFound,
			},
			"/rockets/" + channel + "/messages",
			http.StatusNotFound,
			errorResponse{
				Error: "rocket not found",
			},
		},
		{
			"store failure",
			&fakeQueries{
				err: errors.New("database down"),
			},
			"/rockets/" + channel + "/messages",
			http.StatusServiceUnavailable,
			errorResponse{
				Error: "rocket messages could not be loaded, retry later",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, nil, tt.queries, http.MethodGet, tt.target, "")
			require.Equal(t, tt.status, rec.Code, rec.Body.String())

			var got errorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestHealthz(t *testing.T) {
	tests := []struct {
		name   string
		health *fakeHealth
		status int
		want   healthResponse
	}{
		{
			"database reachable",
			&fakeHealth{},
			http.StatusOK,
			healthResponse{
				Status: "ok",
			},
		},
		{
			"database unreachable",
			&fakeHealth{
				err: errors.New("connection refused"),
			},
			http.StatusServiceUnavailable,
			healthResponse{
				Status: "unavailable",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/healthz", nil)
			rec := httptest.NewRecorder()

			NewRouter(&fakeReceiver{}, &fakeQueries{}, tt.health).ServeHTTP(rec, req)
			require.Equal(t, tt.status, rec.Code)

			var got healthResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestAPIReference(t *testing.T) {
	rec := serve(t, nil, nil, http.MethodGet, "/docs", "")
	require.Equal(t, http.StatusOK, rec.Code)

	assert.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"))
	assert.Contains(t, rec.Body.String(), "Scalar.createApiReference")
	assert.Contains(t, rec.Body.String(), "/docs/swagger.json")
}

func TestSwaggerRedirectsToDocs(t *testing.T) {
	for _, path := range []string{
		"/swagger/index.html",
		"/swagger/doc.json",
		"/swagger/",
	} {
		t.Run(path, func(t *testing.T) {
			rec := serve(t, nil, nil, http.MethodGet, path, "")
			require.Equal(t, http.StatusMovedPermanently, rec.Code)

			assert.Equal(t, "/docs", rec.Header().Get("Location"))
		})
	}
}

func TestAPISpec(t *testing.T) {
	want := []string{
		"/healthz",
		"/messages",
		"/rockets",
		"/rockets/{channel}",
		"/rockets/{channel}/messages",
	}

	rec := serve(t, nil, nil, http.MethodGet, "/docs/swagger.json", "")
	require.Equal(t, http.StatusOK, rec.Code)

	var spec struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &spec))
	assert.Equal(t, want, slices.Sorted(maps.Keys(spec.Paths)))
}

type fakeReceiver struct {
	outcome  rocket.Outcome
	err      error
	received []rocket.Event
}

func (f *fakeReceiver) Receive(_ context.Context, e rocket.Event) (rocket.Outcome, error) {
	f.received = append(f.received, e)
	return f.outcome, f.err
}

func message(kind, payload string) string {
	return `{"metadata":{"channel":"` + channel + `","messageNumber":1,"messageType":"` + kind +
		`","messageTime":"2026-12-13T06:42:25.654021466Z"},"message":` + payload + `}`
}

func sent() rocket.Metadata {
	return rocket.Metadata{
		Channel: channel,
		Number:  1,
		Time:    sentAt,
	}
}

func serve(t *testing.T, r *fakeReceiver, q *fakeQueries, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	if r == nil {
		r = &fakeReceiver{}
	}
	if q == nil {
		q = &fakeQueries{}
	}
	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	NewRouter(r, q, &fakeHealth{}).ServeHTTP(rec, req)
	return rec
}

type fakeQueries struct {
	snapshot  rocket.Snapshot
	snapshots []rocket.Snapshot
	err       error
	gotOpts   usecase.ListOptions
	gotGet    rocket.Channel
	messages  []usecase.MessageRecord
	total     int64
	gotPage   usecase.Page
}

func (f *fakeQueries) Messages(_ context.Context, ch rocket.Channel, page usecase.Page) (usecase.MessagePage, error) {
	f.gotGet = ch
	f.gotPage = page
	return usecase.MessagePage{
		Records:      f.messages,
		Page:         page,
		TotalRecords: f.total,
	}, f.err
}

func (f *fakeQueries) Get(_ context.Context, ch rocket.Channel) (rocket.Snapshot, error) {
	f.gotGet = ch
	return f.snapshot, f.err
}

func (f *fakeQueries) List(_ context.Context, opts usecase.ListOptions) ([]rocket.Snapshot, error) {
	f.gotOpts = opts
	return f.snapshots, f.err
}

func inFlight() rocket.Snapshot {
	return rocket.Snapshot{
		Channel:     channel,
		Status:      rocket.StatusInFlight,
		Type:        "Thor-Agena",
		Speed:       5500,
		Mission:     "SKYLAB",
		LaunchedAt:  launchedAt,
		UpdatedAt:   updatedAt,
		LastApplied: 2,
	}
}

func exploded() rocket.Snapshot {
	return rocket.Snapshot{
		Channel:         explodedChannel,
		Status:          rocket.StatusExploded,
		Type:            "Thor-Agena",
		Speed:           5500,
		Mission:         "SKYLAB",
		ExplosionReason: "PRESSURE_VESSEL_FAILURE",
		LaunchedAt:      launchedAt,
		UpdatedAt:       updatedAt,
		LastApplied:     2,
	}
}

type fakeHealth struct {
	err error
}

func (f *fakeHealth) Ping(context.Context) error {
	return f.err
}
