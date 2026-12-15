//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
	"uuid"

	"rockets/internal/adapter/httpapi"
	"rockets/internal/adapter/persistence"
	"rockets/internal/adapter/persistence/migrations"
	"rockets/internal/usecase"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

const (
	launched       = "RocketLaunched"
	speedIncreased = "RocketSpeedIncreased"
	speedDecreased = "RocketSpeedDecreased"
	missionChanged = "RocketMissionChanged"
	exploded       = "RocketExploded"

	statusInFlight = "IN_FLIGHT"
	statusExploded = "EXPLODED"

	applied   = "applied"
	buffered  = "buffered"
	duplicate = "duplicate"
	ignored   = "ignored"
	pending   = "pending"
)

var router *gin.Engine

type metadata struct {
	Channel       string    `json:"channel"`
	MessageNumber uint64    `json:"messageNumber"`
	MessageTime   time.Time `json:"messageTime"`
	MessageType   string    `json:"messageType"`
}

type envelope struct {
	Metadata metadata `json:"metadata"`
	Message  any      `json:"message"`
}

type launchPayload struct {
	Type        string `json:"type"`
	LaunchSpeed int64  `json:"launchSpeed"`
	Mission     string `json:"mission"`
}

type speedPayload struct {
	By int64 `json:"by"`
}

type missionPayload struct {
	NewMission string `json:"newMission"`
}

type explodedPayload struct {
	Reason string `json:"reason"`
}

type outcomeResponse struct {
	Outcome string `json:"outcome"`
}

type errorResponse struct {
	Error string `json:"error"`
}

type rocket struct {
	Channel           string    `json:"channel"`
	Type              string    `json:"type"`
	Speed             int64     `json:"speed"`
	Mission           string    `json:"mission"`
	Status            string    `json:"status"`
	ExplosionReason   string    `json:"explosionReason"`
	LaunchedAt        time.Time `json:"launchedAt"`
	UpdatedAt         time.Time `json:"updatedAt"`
	LastMessageNumber uint64    `json:"lastMessageNumber"`
}

type messageRecord struct {
	MessageNumber uint64     `json:"messageNumber"`
	MessageType   string     `json:"messageType"`
	MessageTime   time.Time  `json:"messageTime"`
	State         string     `json:"state"`
	ProcessedAt   *time.Time `json:"processedAt"`
}

type pageMetadata struct {
	Page         int   `json:"page"`
	PageSize     int   `json:"pageSize"`
	TotalRecords int64 `json:"totalRecords"`
	TotalPages   int64 `json:"totalPages"`
}

type messagesPage struct {
	Metadata pageMetadata    `json:"metadata"`
	Data     []messageRecord `json:"data"`
}

type wantMessage struct {
	number uint64
	kind   string
	state  string
}

func TestMain(m *testing.M) {
	code, err := run(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(code)
}

func run(m *testing.M) (int, error) {
	ctx := context.Background()
	db, err := postgres.Run(ctx, "postgres:17",
		postgres.WithDatabase("rockets"),
		postgres.WithUsername("rockets"),
		postgres.WithPassword("rockets"),
		postgres.BasicWaitStrategies(),
	)
	defer func() {
		_ = testcontainers.TerminateContainer(db)
	}()
	if err != nil {
		return 0, fmt.Errorf("start postgres: %w", err)
	}
	dsn, err := db.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return 0, fmt.Errorf("postgres connection string: %w", err)
	}

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return 0, fmt.Errorf("open pool: %w", err)
	}
	defer pool.Close()
	if err := migrate(ctx, pool); err != nil {
		return 0, err
	}

	store := persistence.NewStore(pool)
	router = httpapi.NewRouter(usecase.NewIngester(store), usecase.NewQueries(store), store)
	return m.Run(), nil
}

func migrate(ctx context.Context, pool *pgxpool.Pool) error {
	db := stdlib.OpenDBFromPool(pool)
	defer func() {
		_ = db.Close()
	}()
	return migrations.Up(ctx, db)
}

func TestRocketLifecycle(t *testing.T) {
	t.Parallel()
	f := newFlight()

	steps := []struct {
		name    string
		message envelope
		want    rocket
	}{
		{
			name:    "launch",
			message: f.message(1, launched, launchPayload{Type: "Falcon-9", LaunchSpeed: 500, Mission: "ARTEMIS"}),
			want:    f.inFlight("Falcon-9", 500, "ARTEMIS", 1, 1),
		},
		{
			name:    "increase speed",
			message: f.message(2, speedIncreased, speedPayload{By: 3000}),
			want:    f.inFlight("Falcon-9", 3500, "ARTEMIS", 1, 2),
		},
		{
			name:    "decrease speed",
			message: f.message(3, speedDecreased, speedPayload{By: 2500}),
			want:    f.inFlight("Falcon-9", 1000, "ARTEMIS", 1, 3),
		},
		{
			name:    "change mission",
			message: f.message(4, missionChanged, missionPayload{NewMission: "SHUTTLE_MIR"}),
			want:    f.inFlight("Falcon-9", 1000, "SHUTTLE_MIR", 1, 4),
		},
	}
	for _, step := range steps {
		sendExpecting(t, step.message, applied)
		checkRocket(t, step.name, getRocket(t, f.channel), step.want)
	}

	checkMessages(t, f.channel, []wantMessage{
		{1, launched, applied},
		{2, speedIncreased, applied},
		{3, speedDecreased, applied},
		{4, missionChanged, applied},
	})
	checkListed(t, f.channel)
}

func TestOutOfOrderMessages(t *testing.T) {
	t.Parallel()
	f := newFlight()

	sendExpecting(t, f.message(3, speedIncreased, speedPayload{By: 100}), buffered)
	sendExpecting(t, f.message(2, missionChanged, missionPayload{NewMission: "APOLLO"}), buffered)
	sendExpecting(t, f.message(4, speedDecreased, speedPayload{By: 50}), buffered)
	checkNotFound(t, f.channel)

	sendExpecting(t, f.message(1, launched, launchPayload{Type: "Saturn-V", LaunchSpeed: 1000, Mission: "GEMINI"}), applied)
	checkRocket(t, "after the launch fills the gap", getRocket(t, f.channel),
		f.inFlight("Saturn-V", 1050, "APOLLO", 1, 4))

	sendExpecting(t, f.message(6, speedIncreased, speedPayload{By: 200}), buffered)
	checkRocket(t, "while message 5 is missing", getRocket(t, f.channel),
		f.inFlight("Saturn-V", 1050, "APOLLO", 1, 4))
	checkMessages(t, f.channel, []wantMessage{
		{1, launched, applied},
		{2, missionChanged, applied},
		{3, speedIncreased, applied},
		{4, speedDecreased, applied},
		{6, speedIncreased, pending},
	})

	sendExpecting(t, f.message(5, speedDecreased, speedPayload{By: 25}), applied)
	checkRocket(t, "after message 5 arrives", getRocket(t, f.channel),
		f.inFlight("Saturn-V", 1225, "APOLLO", 1, 6))
	checkMessages(t, f.channel, []wantMessage{
		{1, launched, applied},
		{2, missionChanged, applied},
		{3, speedIncreased, applied},
		{4, speedDecreased, applied},
		{5, speedDecreased, applied},
		{6, speedIncreased, applied},
	})
}

func TestShuffledDeliveryMatchesInOrder(t *testing.T) {
	t.Parallel()
	ordered := newFlight()
	shuffled := newFlight()
	sequence := func(f flight) []envelope {
		return []envelope{
			f.message(1, launched, launchPayload{Type: "Atlas", LaunchSpeed: 700, Mission: "MERCURY"}),
			f.message(2, speedIncreased, speedPayload{By: 300}),
			f.message(3, missionChanged, missionPayload{NewMission: "VOSTOK"}),
			f.message(4, speedDecreased, speedPayload{By: 900}),
			f.message(5, speedIncreased, speedPayload{By: 40}),
			f.message(6, exploded, explodedPayload{Reason: "ENGINE_FAILURE"}),
		}
	}

	for _, m := range sequence(ordered) {
		send(t, m)
	}
	messages := sequence(shuffled)
	for _, i := range []int{4, 2, 5, 0, 3, 1, 2, 5} {
		send(t, messages[i])
	}

	want := rocket{
		Type:              "Atlas",
		Speed:             140,
		Mission:           "VOSTOK",
		Status:            statusExploded,
		ExplosionReason:   "ENGINE_FAILURE",
		LaunchedAt:        messageTime(1),
		UpdatedAt:         messageTime(6),
		LastMessageNumber: 6,
	}
	want.Channel = ordered.channel
	checkRocket(t, "in order", getRocket(t, ordered.channel), want)
	want.Channel = shuffled.channel
	checkRocket(t, "shuffled", getRocket(t, shuffled.channel), want)
}

func TestInvalidTransitions(t *testing.T) {
	t.Parallel()

	t.Run("explosion while awaiting launch is not applied", func(t *testing.T) {
		t.Parallel()
		f := newFlight()

		sendExpecting(t, f.message(1, exploded, explodedPayload{Reason: "PRESSURE_VESSEL_FAILURE"}), ignored)
		checkNotFound(t, f.channel)

		sendExpecting(t, f.message(2, launched, launchPayload{Type: "Vega", LaunchSpeed: 800, Mission: "LUNA"}), applied)
		checkRocket(t, "after the launch", getRocket(t, f.channel), rocket{
			Channel:           f.channel,
			Type:              "Vega",
			Speed:             800,
			Mission:           "LUNA",
			Status:            statusInFlight,
			LaunchedAt:        messageTime(2),
			UpdatedAt:         messageTime(2),
			LastMessageNumber: 2,
		})
		checkMessages(t, f.channel, []wantMessage{
			{1, exploded, ignored},
			{2, launched, applied},
		})
	})

	t.Run("speed change while awaiting launch is not applied", func(t *testing.T) {
		t.Parallel()
		f := newFlight()

		sendExpecting(t, f.message(1, speedIncreased, speedPayload{By: 999}), ignored)
		sendExpecting(t, f.message(2, launched, launchPayload{Type: "Soyuz", LaunchSpeed: 100, Mission: "MIR"}), applied)
		checkRocket(t, "after the launch", getRocket(t, f.channel), rocket{
			Channel:           f.channel,
			Type:              "Soyuz",
			Speed:             100,
			Mission:           "MIR",
			Status:            statusInFlight,
			LaunchedAt:        messageTime(2),
			UpdatedAt:         messageTime(2),
			LastMessageNumber: 2,
		})
	})

	t.Run("second launch is not applied", func(t *testing.T) {
		t.Parallel()
		f := newFlight()

		sendExpecting(t, f.message(1, launched, launchPayload{Type: "Ariane", LaunchSpeed: 500, Mission: "ROSETTA"}), applied)
		sendExpecting(t, f.message(2, launched, launchPayload{Type: "Delta", LaunchSpeed: 9000, Mission: "VOYAGER"}), ignored)
		checkRocket(t, "after the second launch", getRocket(t, f.channel), rocket{
			Channel:           f.channel,
			Type:              "Ariane",
			Speed:             500,
			Mission:           "ROSETTA",
			Status:            statusInFlight,
			LaunchedAt:        messageTime(1),
			UpdatedAt:         messageTime(1),
			LastMessageNumber: 2,
		})
	})

	t.Run("nothing is applied after an explosion", func(t *testing.T) {
		t.Parallel()
		f := newFlight()

		sendExpecting(t, f.message(1, launched, launchPayload{Type: "Titan", LaunchSpeed: 2000, Mission: "CASSINI"}), applied)
		sendExpecting(t, f.message(2, exploded, explodedPayload{Reason: "STAGE_SEPARATION"}), applied)
		want := rocket{
			Channel:           f.channel,
			Type:              "Titan",
			Speed:             2000,
			Mission:           "CASSINI",
			Status:            statusExploded,
			ExplosionReason:   "STAGE_SEPARATION",
			LaunchedAt:        messageTime(1),
			UpdatedAt:         messageTime(2),
			LastMessageNumber: 2,
		}
		checkRocket(t, "after the explosion", getRocket(t, f.channel), want)

		sendExpecting(t, f.message(3, speedIncreased, speedPayload{By: 100}), ignored)
		sendExpecting(t, f.message(4, speedDecreased, speedPayload{By: 100}), ignored)
		sendExpecting(t, f.message(5, missionChanged, missionPayload{NewMission: "HUYGENS"}), ignored)
		sendExpecting(t, f.message(6, exploded, explodedPayload{Reason: "ANOTHER_REASON"}), ignored)
		sendExpecting(t, f.message(7, launched, launchPayload{Type: "Titan-II", LaunchSpeed: 1, Mission: "AGAIN"}), ignored)

		want.LastMessageNumber = 7
		checkRocket(t, "after the ignored messages", getRocket(t, f.channel), want)
		checkMessages(t, f.channel, []wantMessage{
			{1, launched, applied},
			{2, exploded, applied},
			{3, speedIncreased, ignored},
			{4, speedDecreased, ignored},
			{5, missionChanged, ignored},
			{6, exploded, ignored},
			{7, launched, ignored},
		})
	})
}

func TestEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("redelivered message is applied once", func(t *testing.T) {
		t.Parallel()
		f := newFlight()

		sendExpecting(t, f.message(1, launched, launchPayload{Type: "Electron", LaunchSpeed: 100, Mission: "CAPSTONE"}), applied)
		sendExpecting(t, f.message(2, speedIncreased, speedPayload{By: 50}), applied)
		sendExpecting(t, f.message(2, speedIncreased, speedPayload{By: 50}), duplicate)
		sendExpecting(t, f.message(2, speedIncreased, speedPayload{By: 7000}), duplicate)
		sendExpecting(t, f.message(1, launched, launchPayload{Type: "Electron", LaunchSpeed: 100, Mission: "CAPSTONE"}), duplicate)

		checkRocket(t, "after redelivery", getRocket(t, f.channel),
			f.inFlight("Electron", 150, "CAPSTONE", 1, 2))
	})

	t.Run("redelivered buffered message stays buffered once", func(t *testing.T) {
		t.Parallel()
		f := newFlight()

		sendExpecting(t, f.message(2, speedIncreased, speedPayload{By: 50}), buffered)
		sendExpecting(t, f.message(2, speedIncreased, speedPayload{By: 50}), duplicate)
		sendExpecting(t, f.message(1, launched, launchPayload{Type: "Electron", LaunchSpeed: 100, Mission: "CAPSTONE"}), applied)

		checkRocket(t, "after the launch", getRocket(t, f.channel),
			f.inFlight("Electron", 150, "CAPSTONE", 1, 2))
	})

	t.Run("speed never drops below zero", func(t *testing.T) {
		t.Parallel()
		f := newFlight()

		sendExpecting(t, f.message(1, launched, launchPayload{Type: "Kestrel", LaunchSpeed: 100, Mission: "LEO"}), applied)
		sendExpecting(t, f.message(2, speedDecreased, speedPayload{By: 500}), applied)
		checkRocket(t, "after the decrease", getRocket(t, f.channel),
			f.inFlight("Kestrel", 0, "LEO", 1, 2))

		sendExpecting(t, f.message(3, speedIncreased, speedPayload{By: 30}), applied)
		checkRocket(t, "after the increase", getRocket(t, f.channel),
			f.inFlight("Kestrel", 30, "LEO", 1, 3))
	})

	t.Run("channel is case insensitive", func(t *testing.T) {
		t.Parallel()
		f := newFlight()
		upper := f
		upper.channel = strings.ToUpper(f.channel)

		sendExpecting(t, upper.message(1, launched, launchPayload{Type: "Antares", LaunchSpeed: 300, Mission: "CYGNUS"}), applied)
		sendExpecting(t, f.message(2, speedIncreased, speedPayload{By: 10}), applied)
		checkRocket(t, "by lowercase channel", getRocket(t, f.channel),
			f.inFlight("Antares", 310, "CYGNUS", 1, 2))
		checkRocket(t, "by uppercase channel", getRocket(t, upper.channel),
			f.inFlight("Antares", 310, "CYGNUS", 1, 2))
	})

	t.Run("invalid messages are rejected and not stored", func(t *testing.T) {
		t.Parallel()
		f := newFlight()
		cases := []struct {
			name string
			body string
		}{
			{"malformed json", `{"metadata":`},
			{"missing metadata", `{"message":{"by":1}}`},
			{"missing message", fmt.Sprintf(`{"metadata":{"channel":%q,"messageNumber":1,"messageTime":"2026-12-15T10:00:01Z","messageType":%q}}`, f.channel, launched)},
			{"invalid channel", `{"metadata":{"channel":"not-a-uuid","messageNumber":1,"messageTime":"2026-12-15T10:00:01Z","messageType":"RocketSpeedIncreased"},"message":{"by":1}}`},
			{"message number zero", fmt.Sprintf(`{"metadata":{"channel":%q,"messageNumber":0,"messageTime":"2026-12-15T10:00:01Z","messageType":%q},"message":{"by":1}}`, f.channel, speedIncreased)},
			{"unknown message type", fmt.Sprintf(`{"metadata":{"channel":%q,"messageNumber":1,"messageTime":"2026-12-15T10:00:01Z","messageType":"RocketRefueled"},"message":{}}`, f.channel)},
			{"launch without speed", fmt.Sprintf(`{"metadata":{"channel":%q,"messageNumber":1,"messageTime":"2026-12-15T10:00:01Z","messageType":%q},"message":{"type":"Falcon-9","mission":"ARTEMIS"}}`, f.channel, launched)},
			{"negative speed change", fmt.Sprintf(`{"metadata":{"channel":%q,"messageNumber":1,"messageTime":"2026-12-15T10:00:01Z","messageType":%q},"message":{"by":-5}}`, f.channel, speedIncreased)},
		}
		for _, tc := range cases {
			status, body := post(t, []byte(tc.body))
			if status != http.StatusBadRequest {
				t.Errorf("%s: status = %d, want %d (body %s)", tc.name, status, http.StatusBadRequest, body)
				continue
			}
			var got errorResponse
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatalf("%s: decode error response: %v", tc.name, err)
			}
			if got.Error == "" {
				t.Errorf("%s: error message is empty", tc.name)
			}
		}

		sendExpecting(t, f.message(1, launched, launchPayload{Type: "Falcon-9", LaunchSpeed: 500, Mission: "ARTEMIS"}), applied)
		checkRocket(t, "after the valid launch", getRocket(t, f.channel),
			f.inFlight("Falcon-9", 500, "ARTEMIS", 1, 1))
		checkMessages(t, f.channel, []wantMessage{{1, launched, applied}})
	})

	t.Run("unknown and invalid channels", func(t *testing.T) {
		t.Parallel()
		unknown := uuid.New().String()

		for _, path := range []string{"/rockets/" + unknown, "/rockets/" + unknown + "/messages"} {
			if status, body := get(t, path); status != http.StatusNotFound {
				t.Errorf("GET %s: status = %d, want %d (body %s)", path, status, http.StatusNotFound, body)
			}
		}
		for _, path := range []string{"/rockets/not-a-uuid", "/rockets/not-a-uuid/messages"} {
			if status, body := get(t, path); status != http.StatusBadRequest {
				t.Errorf("GET %s: status = %d, want %d (body %s)", path, status, http.StatusBadRequest, body)
			}
		}
	})
}

func TestHealthz(t *testing.T) {
	t.Parallel()
	status, body := get(t, "/healthz")
	if status != http.StatusOK {
		t.Fatalf("GET /healthz: status = %d, want %d (body %s)", status, http.StatusOK, body)
	}
	var got struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode health response: %v", err)
	}
	if got.Status != "ok" {
		t.Errorf("status field = %q, want %q", got.Status, "ok")
	}
}

type flight struct {
	channel string
}

func newFlight() flight {
	return flight{channel: uuid.New().String()}
}

func messageTime(number uint64) time.Time {
	return time.Date(2026, time.December, 15, 10, 0, 0, 0, time.UTC).Add(time.Duration(number) * time.Second)
}

func (f flight) message(number uint64, kind string, payload any) envelope {
	return envelope{
		Metadata: metadata{
			Channel:       f.channel,
			MessageNumber: number,
			MessageTime:   messageTime(number),
			MessageType:   kind,
		},
		Message: payload,
	}
}

func (f flight) inFlight(rocketType string, speed int64, mission string, launchedBy, last uint64) rocket {
	return rocket{
		Channel:           f.channel,
		Type:              rocketType,
		Speed:             speed,
		Mission:           mission,
		Status:            statusInFlight,
		LaunchedAt:        messageTime(launchedBy),
		UpdatedAt:         messageTime(last),
		LastMessageNumber: last,
	}
}

func post(t *testing.T, body []byte) (int, []byte) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/messages", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return serve(req)
}

func get(t *testing.T, path string) (int, []byte) {
	t.Helper()
	return serve(httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
}

func serve(req *http.Request) (int, []byte) {
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func send(t *testing.T, m envelope) string {
	t.Helper()
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("encode message: %v", err)
	}
	status, resBody := post(t, body)
	if status != http.StatusOK {
		t.Fatalf("POST message %d (%s): status = %d, want %d (body %s)",
			m.Metadata.MessageNumber, m.Metadata.MessageType, status, http.StatusOK, resBody)
	}
	var got outcomeResponse
	if err := json.Unmarshal(resBody, &got); err != nil {
		t.Fatalf("decode outcome: %v", err)
	}
	return got.Outcome
}

func sendExpecting(t *testing.T, m envelope, want string) {
	t.Helper()
	if got := send(t, m); got != want {
		t.Fatalf("message %d (%s): outcome = %q, want %q", m.Metadata.MessageNumber, m.Metadata.MessageType, got, want)
	}
}

func getRocket(t *testing.T, channel string) rocket {
	t.Helper()
	status, body := get(t, "/rockets/"+channel)
	if status != http.StatusOK {
		t.Fatalf("GET rocket %s: status = %d, want %d (body %s)", channel, status, http.StatusOK, body)
	}
	var got rocket
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode rocket: %v", err)
	}
	return got
}

func checkNotFound(t *testing.T, channel string) {
	t.Helper()
	for _, path := range []string{"/rockets/" + channel, "/rockets/" + channel + "/messages"} {
		if status, body := get(t, path); status != http.StatusNotFound {
			t.Fatalf("GET %s: status = %d, want %d (body %s)", path, status, http.StatusNotFound, body)
		}
	}
}

func checkRocket(t *testing.T, step string, got, want rocket) {
	t.Helper()
	if got.Channel != want.Channel {
		t.Errorf("%s: channel = %q, want %q", step, got.Channel, want.Channel)
	}
	if got.Type != want.Type {
		t.Errorf("%s: type = %q, want %q", step, got.Type, want.Type)
	}
	if got.Speed != want.Speed {
		t.Errorf("%s: speed = %d, want %d", step, got.Speed, want.Speed)
	}
	if got.Mission != want.Mission {
		t.Errorf("%s: mission = %q, want %q", step, got.Mission, want.Mission)
	}
	if got.Status != want.Status {
		t.Errorf("%s: status = %q, want %q", step, got.Status, want.Status)
	}
	if got.ExplosionReason != want.ExplosionReason {
		t.Errorf("%s: explosionReason = %q, want %q", step, got.ExplosionReason, want.ExplosionReason)
	}
	if !got.LaunchedAt.Equal(want.LaunchedAt) {
		t.Errorf("%s: launchedAt = %s, want %s", step, got.LaunchedAt, want.LaunchedAt)
	}
	if !got.UpdatedAt.Equal(want.UpdatedAt) {
		t.Errorf("%s: updatedAt = %s, want %s", step, got.UpdatedAt, want.UpdatedAt)
	}
	if got.LastMessageNumber != want.LastMessageNumber {
		t.Errorf("%s: lastMessageNumber = %d, want %d", step, got.LastMessageNumber, want.LastMessageNumber)
	}
}

func checkMessages(t *testing.T, channel string, want []wantMessage) {
	t.Helper()
	status, body := get(t, "/rockets/"+channel+"/messages")
	if status != http.StatusOK {
		t.Fatalf("GET messages of %s: status = %d, want %d (body %s)", channel, status, http.StatusOK, body)
	}
	var got messagesPage
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	if got.Metadata.TotalRecords != int64(len(want)) {
		t.Errorf("totalRecords = %d, want %d", got.Metadata.TotalRecords, len(want))
	}
	if len(got.Data) != len(want) {
		t.Fatalf("got %d messages, want %d", len(got.Data), len(want))
	}
	for i, w := range want {
		m := got.Data[i]
		number := w.number
		if m.MessageNumber != number {
			t.Errorf("record %d: messageNumber = %d, want %d", i, m.MessageNumber, number)
		}
		if m.MessageType != w.kind {
			t.Errorf("message %d: messageType = %q, want %q", number, m.MessageType, w.kind)
		}
		if !m.MessageTime.Equal(messageTime(number)) {
			t.Errorf("message %d: messageTime = %s, want %s", number, m.MessageTime, messageTime(number))
		}
		if m.State != w.state {
			t.Errorf("message %d: state = %q, want %q", number, m.State, w.state)
		}
		if processed := m.ProcessedAt != nil; processed != (w.state != pending) {
			t.Errorf("message %d: processedAt set = %t, want %t", number, processed, w.state != pending)
		}
	}
}

func checkListed(t *testing.T, channel string) {
	t.Helper()
	status, body := get(t, "/rockets")
	if status != http.StatusOK {
		t.Fatalf("GET /rockets: status = %d, want %d (body %s)", status, http.StatusOK, body)
	}
	var got []rocket
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode rockets: %v", err)
	}
	for _, r := range got {
		if r.Channel == channel {
			return
		}
	}
	t.Errorf("rocket %s missing from GET /rockets", channel)
}
