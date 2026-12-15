package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"rockets/internal/domain/rocket"
	"rockets/internal/usecase"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const channel = "467cbde6-01a1-5883-b6df-9bb52c2a468d"

type fakeReceiver struct {
	outcome  rocket.Outcome
	err      error
	received []rocket.Event
}

func (f *fakeReceiver) Receive(_ context.Context, e rocket.Event) (rocket.Outcome, error) {
	f.received = append(f.received, e)
	return f.outcome, f.err
}

type fakeHealth struct {
	err error
}

func (f *fakeHealth) Ping(context.Context) error {
	return f.err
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
	return usecase.MessagePage{Records: f.messages, Page: page, TotalRecords: f.total}, f.err
}

func (f *fakeQueries) Get(_ context.Context, ch rocket.Channel) (rocket.Snapshot, error) {
	f.gotGet = ch
	return f.snapshot, f.err
}

func (f *fakeQueries) List(_ context.Context, opts usecase.ListOptions) ([]rocket.Snapshot, error) {
	f.gotOpts = opts
	return f.snapshots, f.err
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

func message(kind, payload string) string {
	return `{"metadata":{"channel":"` + channel + `","messageNumber":1,"messageType":"` + kind +
		`","messageTime":"2026-12-13T06:42:25.654021466Z"},"message":` + payload + `}`
}

func TestReceiveMessageAccepted(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		outcome rocket.Outcome
		kind    rocket.Kind
	}{
		{
			"launched",
			message("RocketLaunched", `{"type":"Thor-Agena","launchSpeed":500,"mission":"SKYLAB"}`),
			rocket.OutcomeApplied,
			rocket.KindLaunched,
		},
		{
			"speed increased",
			message("RocketSpeedIncreased", `{"by":5000}`),
			rocket.OutcomeBuffered,
			rocket.KindSpeedIncreased,
		},
		{
			"speed decreased",
			message("RocketSpeedDecreased", `{"by":1500}`),
			rocket.OutcomeDuplicate,
			rocket.KindSpeedDecreased,
		},
		{
			"mission changed",
			message("RocketMissionChanged", `{"newMission":"APOLLO_SOYUZ"}`),
			rocket.OutcomeIgnored,
			rocket.KindMissionChanged,
		},
		{
			"exploded",
			message("RocketExploded", `{"reason":"PRESSURE_VESSEL_FAILURE"}`),
			rocket.OutcomeApplied,
			rocket.KindExploded,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeReceiver{outcome: tt.outcome}
			rec := serve(t, r, nil, http.MethodPost, "/messages", tt.body)

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var got messageResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, tt.outcome.String(), got.Outcome)
			require.Len(t, r.received, 1)
			assert.Equal(t, tt.kind, r.received[0].Kind())
			assert.Equal(t, rocket.Channel(channel), r.received[0].Meta().Channel)
		})
	}
}

func TestReceiveMessageRejected(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"missing metadata", `{"message":{"by":1}}`},
		{"unknown message type", message("RocketLanded", `{"by":1}`)},
		{"malformed json", `{"metadata":`},
		{"invalid channel", strings.Replace(message("RocketSpeedIncreased", `{"by":1}`), channel, "not-a-uuid", 1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeReceiver{}
			rec := serve(t, r, nil, http.MethodPost, "/messages", tt.body)

			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			var got errorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.NotEmpty(t, got.Error)
			assert.Empty(t, r.received)
		})
	}
}

func TestReceiveMessageTooLarge(t *testing.T) {
	body := message("RocketMissionChanged", `{"newMission":"`+strings.Repeat("A", 2<<20)+`"}`)
	rec := serve(t, nil, nil, http.MethodPost, "/messages", body)

	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

func TestReceiveMessageStoreFailure(t *testing.T) {
	r := &fakeReceiver{err: errors.New("database down")}
	rec := serve(t, r, nil, http.MethodPost, "/messages", message("RocketSpeedIncreased", `{"by":1}`))

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	var got errorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.NotEmpty(t, got.Error)
}

func TestListRocketsOptions(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  usecase.ListOptions
	}{
		{"defaults", "", usecase.ListOptions{Sort: usecase.SortByChannel, Order: usecase.Ascending}},
		{
			"speed desc",
			"?sort=speed&order=desc",
			usecase.ListOptions{Sort: usecase.SortBySpeed, Order: usecase.Descending},
		},
		{
			"launchedAt asc",
			"?sort=launchedAt&order=asc",
			usecase.ListOptions{Sort: usecase.SortByLaunchedAt, Order: usecase.Ascending},
		},
		{"mission only", "?sort=mission", usecase.ListOptions{Sort: usecase.SortByMission, Order: usecase.Ascending}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQueries{}
			rec := serve(t, nil, q, http.MethodGet, "/rockets"+tt.query, "")

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, tt.want, q.gotOpts)
		})
	}
}

func TestListRocketsInvalidQuery(t *testing.T) {
	for _, query := range []string{"?sort=altitude", "?order=sideways", "?sort=speed&order=DESC"} {
		t.Run(query, func(t *testing.T) {
			rec := serve(t, nil, nil, http.MethodGet, "/rockets"+query, "")

			require.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}
}

func TestListRocketsEmpty(t *testing.T) {
	rec := serve(t, nil, &fakeQueries{}, http.MethodGet, "/rockets", "")

	require.Equal(t, http.StatusOK, rec.Code)
	var got []rocketResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.NotNil(t, got)
	assert.Empty(t, got)
}

func TestListRocketsReturnsRockets(t *testing.T) {
	q := &fakeQueries{snapshots: []rocket.Snapshot{inFlight(), exploded()}}
	rec := serve(t, nil, q, http.MethodGet, "/rockets", "")

	require.Equal(t, http.StatusOK, rec.Code)
	var got []rocketResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	want := []rocketResponse{inFlightResponse(), explodedResponse()}
	require.Len(t, got, len(want))
	for i := range want {
		checkRocket(t, got[i], want[i])
	}
}

func TestListRocketsStoreFailure(t *testing.T) {
	rec := serve(t, nil, &fakeQueries{err: errors.New("database down")}, http.MethodGet, "/rockets", "")

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestGetRocket(t *testing.T) {
	q := &fakeQueries{snapshot: inFlight()}
	rec := serve(t, nil, q, http.MethodGet, "/rockets/"+strings.ToUpper(channel), "")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, rocket.Channel(channel), q.gotGet)
	var got rocketResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	checkRocket(t, got, inFlightResponse())
}

func TestGetRocketErrors(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		err    error
		status int
	}{
		{"not found", "/rockets/" + channel, usecase.ErrNotFound, http.StatusNotFound},
		{"invalid channel", "/rockets/not-a-uuid", nil, http.StatusBadRequest},
		{"store failure", "/rockets/" + channel, errors.New("database down"), http.StatusServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, nil, &fakeQueries{err: tt.err}, http.MethodGet, tt.path, "")

			require.Equal(t, tt.status, rec.Code)
			var got errorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.NotEmpty(t, got.Error)
		})
	}
}

func TestListRocketMessages(t *testing.T) {
	received := time.Date(2026, 12, 13, 6, 42, 27, 0, time.UTC)
	sent := received.Add(-time.Second)
	q := &fakeQueries{total: 2, messages: []usecase.MessageRecord{
		{
			Event: rocket.SpeedIncreased{
				Metadata: rocket.Metadata{Channel: channel, Number: 2, Time: sent},
				By:       3000,
			},
			State:       usecase.MessageApplied,
			ReceivedAt:  received,
			ProcessedAt: received,
		},
		{
			Event: rocket.MissionChanged{
				Metadata:   rocket.Metadata{Channel: channel, Number: 4, Time: received},
				NewMission: "SHUTTLE_MIR",
			},
			State:      usecase.MessagePending,
			ReceivedAt: received,
		},
	}}
	rec := serve(t, nil, q, http.MethodGet, "/rockets/"+channel+"/messages", "")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.Page{Number: 1, Size: 100}, q.gotPage)
	var got rocketMessagesResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, 1, got.Metadata.Page)
	assert.Equal(t, 100, got.Metadata.PageSize)
	assert.Equal(t, int64(2), got.Metadata.TotalRecords)
	assert.Equal(t, int64(1), got.Metadata.TotalPages)
	require.Len(t, got.Data, 2)

	speed := got.Data[0]
	assert.Equal(t, uint64(2), speed.MessageNumber)
	assert.Equal(t, "RocketSpeedIncreased", speed.MessageType)
	assert.Equal(t, "applied", speed.State)
	assert.WithinDuration(t, sent, speed.MessageTime, 0, "messageTime")
	assert.WithinDuration(t, received, speed.ReceivedAt, 0, "receivedAt")
	require.NotNil(t, speed.ProcessedAt)
	assert.WithinDuration(t, received, *speed.ProcessedAt, 0, "processedAt")
	var speedPayload struct {
		By int64 `json:"by"`
	}
	require.NoError(t, json.Unmarshal(speed.Message, &speedPayload))
	assert.Equal(t, int64(3000), speedPayload.By)

	mission := got.Data[1]
	assert.Equal(t, uint64(4), mission.MessageNumber)
	assert.Equal(t, "RocketMissionChanged", mission.MessageType)
	assert.Equal(t, "pending", mission.State)
	assert.WithinDuration(t, received, mission.MessageTime, 0, "messageTime")
	assert.WithinDuration(t, received, mission.ReceivedAt, 0, "receivedAt")
	assert.Nil(t, mission.ProcessedAt)
	var missionPayload struct {
		NewMission string `json:"newMission"`
	}
	require.NoError(t, json.Unmarshal(mission.Message, &missionPayload))
	assert.Equal(t, "SHUTTLE_MIR", missionPayload.NewMission)
}

func TestListRocketMessagesPageParameters(t *testing.T) {
	q := &fakeQueries{total: 250}
	rec := serve(t, nil, q, http.MethodGet, "/rockets/"+channel+"/messages?page=3&limit=50", "")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.Page{Number: 3, Size: 50}, q.gotPage)
	var got rocketMessagesResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, 3, got.Metadata.Page)
	assert.Equal(t, 50, got.Metadata.PageSize)
	assert.Equal(t, int64(250), got.Metadata.TotalRecords)
	assert.Equal(t, int64(5), got.Metadata.TotalPages)
	assert.NotNil(t, got.Data)
	assert.Empty(t, got.Data)
}

func TestListRocketMessagesInvalidPageUsesDefaults(t *testing.T) {
	tests := []struct {
		query string
		want  usecase.Page
	}{
		{"?page=0&limit=0", usecase.Page{Number: 1, Size: 100}},
		{"?page=abc&limit=all", usecase.Page{Number: 1, Size: 100}},
		{"?page=-3&limit=-1", usecase.Page{Number: 1, Size: 100}},
		{"?page=2&limit=500", usecase.Page{Number: 2, Size: 100}},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			q := &fakeQueries{}
			rec := serve(t, nil, q, http.MethodGet, "/rockets/"+channel+"/messages"+tt.query, "")

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, tt.want, q.gotPage)
			var got rocketMessagesResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, tt.want.Number, got.Metadata.Page)
			assert.Equal(t, tt.want.Size, got.Metadata.PageSize)
		})
	}
}

func TestListRocketMessagesErrors(t *testing.T) {
	tests := []struct {
		name   string
		target string
		err    error
		want   int
	}{
		{"invalid channel", "/rockets/not-a-uuid/messages", nil, http.StatusBadRequest},
		{"unknown rocket", "/rockets/" + channel + "/messages", usecase.ErrNotFound, http.StatusNotFound},
		{
			"store failure",
			"/rockets/" + channel + "/messages",
			errors.New("database down"),
			http.StatusServiceUnavailable,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, nil, &fakeQueries{err: tt.err}, http.MethodGet, tt.target, "")
			assert.Equal(t, tt.want, rec.Code, rec.Body.String())
		})
	}
}

func TestHealthz(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		want       string
	}{
		{name: "database reachable", wantStatus: http.StatusOK, want: healthOK},
		{
			name:       "database unreachable",
			err:        errors.New("connection refused"),
			wantStatus: http.StatusServiceUnavailable,
			want:       healthUnavailable,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/healthz", nil)
			rec := httptest.NewRecorder()
			NewRouter(&fakeReceiver{}, &fakeQueries{}, &fakeHealth{err: tt.err}).ServeHTTP(rec, req)

			require.Equal(t, tt.wantStatus, rec.Code)
			var got healthResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, tt.want, got.Status)
		})
	}
}

func TestAPIReference(t *testing.T) {
	rec := serve(t, nil, nil, http.MethodGet, "/docs", "")

	require.Equal(t, http.StatusOK, rec.Code)
	contentType := rec.Header().Get("Content-Type")
	assert.Truef(t, strings.HasPrefix(contentType, "text/html"), "content type = %q, want text/html", contentType)
	for _, want := range []string{"Scalar.createApiReference", "/docs/swagger.json"} {
		assert.Contains(t, rec.Body.String(), want)
	}
}

func TestSwaggerRedirectsToDocs(t *testing.T) {
	for _, path := range []string{"/swagger/index.html", "/swagger/doc.json", "/swagger/"} {
		rec := serve(t, nil, nil, http.MethodGet, path, "")

		assert.Equal(t, http.StatusMovedPermanently, rec.Code, "GET %s", path)
		assert.Equal(t, "/docs", rec.Header().Get("Location"), "GET %s", path)
	}
}

func TestAPISpec(t *testing.T) {
	rec := serve(t, nil, nil, http.MethodGet, "/docs/swagger.json", "")

	require.Equal(t, http.StatusOK, rec.Code)
	var spec struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &spec))
	for _, path := range []string{"/messages", "/rockets", "/rockets/{channel}", "/rockets/{channel}/messages", "/healthz"} {
		assert.Contains(t, spec.Paths, path)
	}
}

func inFlight() rocket.Snapshot {
	return rocket.Snapshot{
		Channel:     channel,
		Status:      rocket.StatusInFlight,
		Type:        "Thor-Agena",
		Speed:       5500,
		Mission:     "SKYLAB",
		LaunchedAt:  time.Date(2026, 12, 13, 6, 42, 25, 654021466, time.UTC),
		UpdatedAt:   time.Date(2026, 12, 13, 6, 42, 26, 609052175, time.UTC),
		LastApplied: 2,
	}
}

func exploded() rocket.Snapshot {
	s := inFlight()
	s.Channel = "94d2d901-8dbc-5fa1-8b49-7c50972e76a1"
	s.Status = rocket.StatusExploded
	s.ExplosionReason = "PRESSURE_VESSEL_FAILURE"
	return s
}

func inFlightResponse() rocketResponse {
	return rocketResponse{
		Channel:           channel,
		Type:              "Thor-Agena",
		Speed:             5500,
		Mission:           "SKYLAB",
		Status:            "IN_FLIGHT",
		LaunchedAt:        time.Date(2026, 12, 13, 6, 42, 25, 654021466, time.UTC),
		UpdatedAt:         time.Date(2026, 12, 13, 6, 42, 26, 609052175, time.UTC),
		LastMessageNumber: 2,
	}
}

func explodedResponse() rocketResponse {
	r := inFlightResponse()
	r.Channel = "94d2d901-8dbc-5fa1-8b49-7c50972e76a1"
	r.Status = "EXPLODED"
	r.ExplosionReason = "PRESSURE_VESSEL_FAILURE"
	return r
}

func checkRocket(t *testing.T, got, want rocketResponse) {
	t.Helper()
	assert.Equal(t, want.Channel, got.Channel)
	assert.Equal(t, want.Type, got.Type, want.Channel)
	assert.Equal(t, want.Mission, got.Mission, want.Channel)
	assert.Equal(t, want.Speed, got.Speed, want.Channel)
	assert.Equal(t, want.LastMessageNumber, got.LastMessageNumber, want.Channel)
	assert.Equal(t, want.Status, got.Status, want.Channel)
	assert.Equal(t, want.ExplosionReason, got.ExplosionReason, want.Channel)
	assert.WithinDuration(t, want.LaunchedAt, got.LaunchedAt, 0, "launchedAt")
	assert.WithinDuration(t, want.UpdatedAt, got.UpdatedAt, 0, "updatedAt")
}
