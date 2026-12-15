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

	"github.com/gin-gonic/gin"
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
		{"launched", message("RocketLaunched", `{"type":"Thor-Agena","launchSpeed":500,"mission":"SKYLAB"}`), rocket.OutcomeApplied, rocket.KindLaunched},
		{"speed increased", message("RocketSpeedIncreased", `{"by":5000}`), rocket.OutcomeBuffered, rocket.KindSpeedIncreased},
		{"speed decreased", message("RocketSpeedDecreased", `{"by":1500}`), rocket.OutcomeDuplicate, rocket.KindSpeedDecreased},
		{"mission changed", message("RocketMissionChanged", `{"newMission":"APOLLO_SOYUZ"}`), rocket.OutcomeIgnored, rocket.KindMissionChanged},
		{"exploded", message("RocketExploded", `{"reason":"PRESSURE_VESSEL_FAILURE"}`), rocket.OutcomeApplied, rocket.KindExploded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeReceiver{outcome: tt.outcome}
			rec := serve(t, r, nil, http.MethodPost, "/messages", tt.body)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
			}
			var got messageResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode response %s: %v", rec.Body, err)
			}
			if want := (messageResponse{Outcome: tt.outcome.String()}); got != want {
				t.Errorf("response = %+v, want %+v", got, want)
			}
			if len(r.received) != 1 || r.received[0].Kind() != tt.kind {
				t.Fatalf("received = %v, want one %s", r.received, tt.kind)
			}
			if r.received[0].Meta().Channel != channel {
				t.Errorf("channel = %q, want %q", r.received[0].Meta().Channel, channel)
			}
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

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body %s", rec.Code, rec.Body)
			}
			var got errorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode error response %s: %v", rec.Body, err)
			}
			if got.Error == "" {
				t.Error("error message is empty")
			}
			if len(r.received) != 0 {
				t.Errorf("receiver called %d times, want 0", len(r.received))
			}
		})
	}
}

func TestReceiveMessageTooLarge(t *testing.T) {
	body := message("RocketMissionChanged", `{"newMission":"`+strings.Repeat("A", 2<<20)+`"}`)
	rec := serve(t, nil, nil, http.MethodPost, "/messages", body)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rec.Code)
	}
}

func TestReceiveMessageStoreFailure(t *testing.T) {
	r := &fakeReceiver{err: errors.New("database down")}
	rec := serve(t, r, nil, http.MethodPost, "/messages", message("RocketSpeedIncreased", `{"by":1}`))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	var got errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode error response %s: %v", rec.Body, err)
	}
	if got.Error == "" {
		t.Error("error message is empty")
	}
}

func TestListRocketsOptions(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  usecase.ListOptions
	}{
		{"defaults", "", usecase.ListOptions{Sort: usecase.SortByChannel, Order: usecase.Ascending}},
		{"speed desc", "?sort=speed&order=desc", usecase.ListOptions{Sort: usecase.SortBySpeed, Order: usecase.Descending}},
		{"launchedAt asc", "?sort=launchedAt&order=asc", usecase.ListOptions{Sort: usecase.SortByLaunchedAt, Order: usecase.Ascending}},
		{"mission only", "?sort=mission", usecase.ListOptions{Sort: usecase.SortByMission, Order: usecase.Ascending}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQueries{}
			rec := serve(t, nil, q, http.MethodGet, "/rockets"+tt.query, "")

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
			}
			if q.gotOpts != tt.want {
				t.Errorf("options = %+v, want %+v", q.gotOpts, tt.want)
			}
		})
	}
}

func TestListRocketsInvalidQuery(t *testing.T) {
	for _, query := range []string{"?sort=altitude", "?order=sideways", "?sort=speed&order=DESC"} {
		t.Run(query, func(t *testing.T) {
			rec := serve(t, nil, nil, http.MethodGet, "/rockets"+query, "")

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
		})
	}
}

func TestListRocketsEmpty(t *testing.T) {
	rec := serve(t, nil, &fakeQueries{}, http.MethodGet, "/rockets", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var got []rocketResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode rockets %s: %v", rec.Body, err)
	}
	if got == nil || len(got) != 0 {
		t.Errorf("rockets = %v, want an empty array", got)
	}
}

func TestListRocketsReturnsRockets(t *testing.T) {
	q := &fakeQueries{snapshots: []rocket.Snapshot{inFlight(), exploded()}}
	rec := serve(t, nil, q, http.MethodGet, "/rockets", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var got []rocketResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode rockets %s: %v", rec.Body, err)
	}
	want := []rocketResponse{inFlightResponse(), explodedResponse()}
	if len(got) != len(want) {
		t.Fatalf("got %d rockets, want %d", len(got), len(want))
	}
	for i := range want {
		checkRocket(t, got[i], want[i])
	}
}

func TestListRocketsStoreFailure(t *testing.T) {
	rec := serve(t, nil, &fakeQueries{err: errors.New("database down")}, http.MethodGet, "/rockets", "")

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestGetRocket(t *testing.T) {
	q := &fakeQueries{snapshot: inFlight()}
	rec := serve(t, nil, q, http.MethodGet, "/rockets/"+strings.ToUpper(channel), "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
	}
	if q.gotGet != channel {
		t.Errorf("queried channel = %q, want %q", q.gotGet, channel)
	}
	var got rocketResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode rocket %s: %v", rec.Body, err)
	}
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

			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d", rec.Code, tt.status)
			}
			var got errorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode error response %s: %v", rec.Body, err)
			}
			if got.Error == "" {
				t.Error("error message is empty")
			}
		})
	}
}

func TestListRocketMessages(t *testing.T) {
	received := time.Date(2026, 12, 13, 6, 42, 27, 0, time.UTC)
	sent := received.Add(-time.Second)
	q := &fakeQueries{total: 2, messages: []usecase.MessageRecord{
		{
			Event:       rocket.SpeedIncreased{Metadata: rocket.Metadata{Channel: channel, Number: 2, Time: sent}, By: 3000},
			State:       usecase.MessageApplied,
			ReceivedAt:  received,
			ProcessedAt: received,
		},
		{
			Event:      rocket.MissionChanged{Metadata: rocket.Metadata{Channel: channel, Number: 4, Time: received}, NewMission: "SHUTTLE_MIR"},
			State:      usecase.MessagePending,
			ReceivedAt: received,
		},
	}}
	rec := serve(t, nil, q, http.MethodGet, "/rockets/"+channel+"/messages", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
	}
	if want := (usecase.Page{Number: 1, Size: 100}); q.gotPage != want {
		t.Errorf("queried page %+v, want default %+v", q.gotPage, want)
	}
	var got rocketMessagesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode messages %s: %v", rec.Body, err)
	}
	if want := (pageMetadata{Page: 1, PageSize: 100, TotalRecords: 2, TotalPages: 1}); got.Metadata != want {
		t.Errorf("metadata = %+v, want %+v", got.Metadata, want)
	}
	if len(got.Data) != 2 {
		t.Fatalf("got %d messages, want 2", len(got.Data))
	}

	speed := got.Data[0]
	if speed.MessageNumber != 2 || speed.MessageType != "RocketSpeedIncreased" || speed.State != "applied" {
		t.Errorf("speed message = %d %s %s, want 2 RocketSpeedIncreased applied", speed.MessageNumber, speed.MessageType, speed.State)
	}
	if !speed.MessageTime.Equal(sent) || !speed.ReceivedAt.Equal(received) {
		t.Errorf("speed message times = %v, %v; want %v, %v", speed.MessageTime, speed.ReceivedAt, sent, received)
	}
	if speed.ProcessedAt == nil || !speed.ProcessedAt.Equal(received) {
		t.Errorf("speed message processedAt = %v, want %v", speed.ProcessedAt, received)
	}
	var speedPayload struct {
		By int64 `json:"by"`
	}
	if err := json.Unmarshal(speed.Message, &speedPayload); err != nil {
		t.Fatalf("decode speed payload %s: %v", speed.Message, err)
	}
	if speedPayload.By != 3000 {
		t.Errorf("speed payload by = %d, want 3000", speedPayload.By)
	}

	mission := got.Data[1]
	if mission.MessageNumber != 4 || mission.MessageType != "RocketMissionChanged" || mission.State != "pending" {
		t.Errorf("mission message = %d %s %s, want 4 RocketMissionChanged pending", mission.MessageNumber, mission.MessageType, mission.State)
	}
	if !mission.MessageTime.Equal(received) || !mission.ReceivedAt.Equal(received) {
		t.Errorf("mission message times = %v, %v; want %v", mission.MessageTime, mission.ReceivedAt, received)
	}
	if mission.ProcessedAt != nil {
		t.Errorf("pending message processedAt = %v, want none", mission.ProcessedAt)
	}
	var missionPayload struct {
		NewMission string `json:"newMission"`
	}
	if err := json.Unmarshal(mission.Message, &missionPayload); err != nil {
		t.Fatalf("decode mission payload %s: %v", mission.Message, err)
	}
	if missionPayload.NewMission != "SHUTTLE_MIR" {
		t.Errorf("mission payload newMission = %q, want SHUTTLE_MIR", missionPayload.NewMission)
	}
}

func TestListRocketMessagesPageParameters(t *testing.T) {
	q := &fakeQueries{total: 250}
	rec := serve(t, nil, q, http.MethodGet, "/rockets/"+channel+"/messages?page=3&limit=50", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
	}
	if want := (usecase.Page{Number: 3, Size: 50}); q.gotPage != want {
		t.Errorf("queried page %+v, want %+v", q.gotPage, want)
	}
	var got rocketMessagesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode messages %s: %v", rec.Body, err)
	}
	if want := (pageMetadata{Page: 3, PageSize: 50, TotalRecords: 250, TotalPages: 5}); got.Metadata != want {
		t.Errorf("metadata = %+v, want %+v", got.Metadata, want)
	}
	if got.Data == nil || len(got.Data) != 0 {
		t.Errorf("data = %v, want an empty array", got.Data)
	}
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

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
			}
			if q.gotPage != tt.want {
				t.Errorf("queried page %+v, want %+v", q.gotPage, tt.want)
			}
			var got rocketMessagesResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode messages %s: %v", rec.Body, err)
			}
			if got.Metadata.Page != tt.want.Number || got.Metadata.PageSize != tt.want.Size {
				t.Errorf("metadata page %d size %d, want %d %d", got.Metadata.Page, got.Metadata.PageSize, tt.want.Number, tt.want.Size)
			}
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
		{"store failure", "/rockets/" + channel + "/messages", errors.New("database down"), http.StatusServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, nil, &fakeQueries{err: tt.err}, http.MethodGet, tt.target, "")
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d; body %s", rec.Code, tt.want, rec.Body)
			}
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
		{name: "database unreachable", err: errors.New("connection refused"), wantStatus: http.StatusServiceUnavailable, want: healthUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/healthz", nil)
			rec := httptest.NewRecorder()
			NewRouter(&fakeReceiver{}, &fakeQueries{}, &fakeHealth{err: tt.err}).ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			var got healthResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode health response: %v", err)
			}
			if got.Status != tt.want {
				t.Errorf("status field = %q, want %q", got.Status, tt.want)
			}
		})
	}
}

func TestAPIReference(t *testing.T) {
	rec := serve(t, nil, nil, http.MethodGet, "/docs", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
		t.Errorf("content type = %q, want text/html", got)
	}
	for _, want := range []string{"Scalar.createApiReference", "/docs/swagger.json"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("page does not contain %q", want)
		}
	}
}

func TestSwaggerRedirectsToDocs(t *testing.T) {
	for _, path := range []string{"/swagger/index.html", "/swagger/doc.json", "/swagger/"} {
		rec := serve(t, nil, nil, http.MethodGet, path, "")

		if rec.Code != http.StatusMovedPermanently {
			t.Errorf("GET %s: status = %d, want %d", path, rec.Code, http.StatusMovedPermanently)
		}
		if got := rec.Header().Get("Location"); got != "/docs" {
			t.Errorf("GET %s: Location = %q, want /docs", path, got)
		}
	}
}

func TestAPISpec(t *testing.T) {
	rec := serve(t, nil, nil, http.MethodGet, "/docs/swagger.json", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var spec struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &spec); err != nil {
		t.Fatalf("decode swagger spec: %v", err)
	}
	for _, path := range []string{"/messages", "/rockets", "/rockets/{channel}", "/rockets/{channel}/messages", "/healthz"} {
		if _, ok := spec.Paths[path]; !ok {
			t.Errorf("spec is missing path %s", path)
		}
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
	if got.Channel != want.Channel || got.Type != want.Type || got.Mission != want.Mission {
		t.Errorf("rocket = %s %s %s, want %s %s %s", got.Channel, got.Type, got.Mission, want.Channel, want.Type, want.Mission)
	}
	if got.Speed != want.Speed || got.LastMessageNumber != want.LastMessageNumber {
		t.Errorf("speed, last message = %d, %d; want %d, %d", got.Speed, got.LastMessageNumber, want.Speed, want.LastMessageNumber)
	}
	if got.Status != want.Status || got.ExplosionReason != want.ExplosionReason {
		t.Errorf("status = %s %q, want %s %q", got.Status, got.ExplosionReason, want.Status, want.ExplosionReason)
	}
	if !got.LaunchedAt.Equal(want.LaunchedAt) || !got.UpdatedAt.Equal(want.UpdatedAt) {
		t.Errorf("times = %v, %v; want %v, %v", got.LaunchedAt, got.UpdatedAt, want.LaunchedAt, want.UpdatedAt)
	}
}

func TestTraced(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/messages", true},
		{"/rockets", true},
		{"/rockets/" + channel + "/messages", true},
		{"/docs", false},
		{"/docs/swagger.json", false},
		{"/swagger/index.html", false},
		{"/healthz", false},
	}
	for _, tt := range tests {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, tt.path, nil)
		if got := traced(c); got != tt.want {
			t.Errorf("traced(%s) = %t, want %t", tt.path, got, tt.want)
		}
	}
}
