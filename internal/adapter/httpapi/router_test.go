package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"rockets/internal/adapter/httpapi"
	"rockets/internal/app"
	"rockets/internal/domain/rocket"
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

type fakeQueries struct {
	snapshot  rocket.Snapshot
	snapshots []rocket.Snapshot
	err       error
	gotOpts   app.ListOptions
	gotGet    rocket.Channel
	messages  []app.MessageRecord
	total     int64
	gotPage   app.Page
}

func (f *fakeQueries) Messages(_ context.Context, ch rocket.Channel, page app.Page) (app.MessagePage, error) {
	f.gotGet = ch
	f.gotPage = page
	return app.MessagePage{Records: f.messages, Page: page, TotalRecords: f.total}, f.err
}

func (f *fakeQueries) Get(_ context.Context, ch rocket.Channel) (rocket.Snapshot, error) {
	f.gotGet = ch
	return f.snapshot, f.err
}

func (f *fakeQueries) List(_ context.Context, opts app.ListOptions) ([]rocket.Snapshot, error) {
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
	httpapi.NewRouter(r, q).ServeHTTP(rec, req)
	return rec
}

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return v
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
			got := decodeBody[map[string]string](t, rec)
			if got["outcome"] != tt.outcome.String() {
				t.Errorf("outcome = %q, want %q", got["outcome"], tt.outcome.String())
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
			if got := decodeBody[map[string]string](t, rec); got["error"] == "" {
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
	if got := decodeBody[map[string]string](t, rec); got["error"] == "" {
		t.Error("error message is empty")
	}
}

func TestListRocketsOptions(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  app.ListOptions
	}{
		{"defaults", "", app.ListOptions{Sort: app.SortByChannel, Order: app.Ascending}},
		{"speed desc", "?sort=speed&order=desc", app.ListOptions{Sort: app.SortBySpeed, Order: app.Descending}},
		{"launchedAt asc", "?sort=launchedAt&order=asc", app.ListOptions{Sort: app.SortByLaunchedAt, Order: app.Ascending}},
		{"mission only", "?sort=mission", app.ListOptions{Sort: app.SortByMission, Order: app.Ascending}},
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
	if got := strings.TrimSpace(rec.Body.String()); got != "[]" {
		t.Errorf("body = %s, want []", got)
	}
}

func TestListRocketsReturnsRockets(t *testing.T) {
	q := &fakeQueries{snapshots: []rocket.Snapshot{inFlight(), exploded()}}
	rec := serve(t, nil, q, http.MethodGet, "/rockets", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	got := decodeBody[[]map[string]any](t, rec)
	if len(got) != 2 {
		t.Fatalf("got %d rockets, want 2", len(got))
	}
	if got[0]["channel"] != channel || got[1]["explosionReason"] != "PRESSURE_VESSEL_FAILURE" {
		t.Errorf("unexpected rockets: %v", got)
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
	got := decodeBody[map[string]any](t, rec)
	want := map[string]any{
		"channel":           channel,
		"type":              "Thor-Agena",
		"speed":             5500.0,
		"mission":           "SKYLAB",
		"status":            "IN_FLIGHT",
		"launchedAt":        "2026-12-13T06:42:25.654021466Z",
		"updatedAt":         "2026-12-13T06:42:26.609052175Z",
		"lastMessageNumber": 2.0,
	}
	if len(got) != len(want) {
		t.Errorf("fields = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
}

func TestGetRocketErrors(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		err    error
		status int
	}{
		{"not found", "/rockets/" + channel, app.ErrNotFound, http.StatusNotFound},
		{"invalid channel", "/rockets/not-a-uuid", nil, http.StatusBadRequest},
		{"store failure", "/rockets/" + channel, errors.New("database down"), http.StatusServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, nil, &fakeQueries{err: tt.err}, http.MethodGet, tt.path, "")

			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d", rec.Code, tt.status)
			}
			if got := decodeBody[map[string]string](t, rec); got["error"] == "" {
				t.Error("error message is empty")
			}
		})
	}
}

func TestListRocketMessages(t *testing.T) {
	received := time.Date(2026, 12, 13, 6, 42, 27, 0, time.UTC)
	event := rocket.SpeedIncreased{
		Metadata: rocket.Metadata{Channel: channel, Number: 2, Time: received.Add(-time.Second)},
		By:       3000,
	}
	q := &fakeQueries{total: 2, messages: []app.MessageRecord{
		{Event: event, State: app.MessageApplied, ReceivedAt: received, ProcessedAt: received},
		{Event: rocket.MissionChanged{Metadata: rocket.Metadata{Channel: channel, Number: 4, Time: received}, NewMission: "SHUTTLE_MIR"}, State: app.MessagePending, ReceivedAt: received},
	}}
	rec := serve(t, nil, q, http.MethodGet, "/rockets/"+channel+"/messages", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
	}
	if want := (app.Page{Number: 1, Size: 100}); q.gotPage != want {
		t.Errorf("queried page %+v, want default %+v", q.gotPage, want)
	}
	body := decodeBody[struct {
		Metadata map[string]any   `json:"metadata"`
		Data     []map[string]any `json:"data"`
	}](t, rec)
	wantMeta := map[string]any{"page": 1.0, "pageSize": 100.0, "totalRecords": 2.0, "totalPages": 1.0}
	if !reflect.DeepEqual(body.Metadata, wantMeta) {
		t.Errorf("metadata = %v, want %v", body.Metadata, wantMeta)
	}
	got := body.Data
	if len(got) != 2 {
		t.Fatalf("got %d messages, want 2: %s", len(got), rec.Body)
	}
	first, second := got[0], got[1]
	if first["messageNumber"] != 2.0 || first["messageType"] != "RocketSpeedIncreased" || first["state"] != "applied" {
		t.Errorf("first message = %v", first)
	}
	if payload, ok := first["message"].(map[string]any); !ok || payload["by"] != 3000.0 {
		t.Errorf("first message payload = %v, want by 3000", first["message"])
	}
	if _, ok := first["processedAt"]; !ok {
		t.Error("applied message has no processedAt")
	}
	if _, ok := second["processedAt"]; ok || second["state"] != "pending" {
		t.Errorf("pending message = %v, want state pending without processedAt", second)
	}
}

func TestListRocketMessagesPageParameters(t *testing.T) {
	q := &fakeQueries{total: 250}
	rec := serve(t, nil, q, http.MethodGet, "/rockets/"+channel+"/messages?page=3&pageSize=50", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
	}
	if want := (app.Page{Number: 3, Size: 50}); q.gotPage != want {
		t.Errorf("queried page %+v, want %+v", q.gotPage, want)
	}
	body := decodeBody[map[string]any](t, rec)
	wantMeta := map[string]any{"page": 3.0, "pageSize": 50.0, "totalRecords": 250.0, "totalPages": 5.0}
	if !reflect.DeepEqual(body["metadata"], wantMeta) {
		t.Errorf("metadata = %v, want %v", body["metadata"], wantMeta)
	}
	if data, ok := body["data"].([]any); !ok || len(data) != 0 {
		t.Errorf("data = %v, want an empty array", body["data"])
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
		{"page zero", "/rockets/" + channel + "/messages?page=0", nil, http.StatusBadRequest},
		{"page size over max", "/rockets/" + channel + "/messages?pageSize=101", nil, http.StatusBadRequest},
		{"page size not a number", "/rockets/" + channel + "/messages?pageSize=all", nil, http.StatusBadRequest},
		{"unknown rocket", "/rockets/" + channel + "/messages", app.ErrNotFound, http.StatusNotFound},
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

func TestSwaggerUI(t *testing.T) {
	rec := serve(t, nil, nil, http.MethodGet, "/swagger/index.html", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestSwaggerSpec(t *testing.T) {
	rec := serve(t, nil, nil, http.MethodGet, "/swagger/doc.json", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	spec := decodeBody[struct {
		Paths map[string]any `json:"paths"`
	}](t, rec)
	for _, path := range []string{"/messages", "/rockets", "/rockets/{channel}"} {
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
