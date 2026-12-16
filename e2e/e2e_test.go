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
	"testing"
	"time"

	"rockets/internal/adapter/httpapi"
	"rockets/internal/adapter/persistence"
	"rockets/internal/adapter/persistence/migrations"
	"rockets/internal/usecase"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

var (
	router   *gin.Engine
	notFound = errorResult{
		Status: http.StatusNotFound,
		Body: errorResponse{
			Error: "rocket not found",
		},
	}
)

func TestMain(m *testing.M) {
	code, err := run(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(code)
}

func TestRocketLifecycle(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		channel      string
		given        []envelope
		message      envelope
		want         outcomeResponse
		wantRocket   rocket
		wantMessages messagesPage
	}{
		{
			"launch",
			"00000000-0000-4000-8000-000000000101",
			nil,
			launch(1, "Falcon-9", 500, "ARTEMIS"),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000101",
				Type:              "Falcon-9",
				Speed:             500,
				Mission:           "ARTEMIS",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(1),
				LastMessageNumber: 1,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 1,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
				},
			},
		},
		{
			"increase speed",
			"00000000-0000-4000-8000-000000000102",
			[]envelope{
				launch(1, "Falcon-9", 500, "ARTEMIS"),
			},
			increase(2, 3000),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000102",
				Type:              "Falcon-9",
				Speed:             3500,
				Mission:           "ARTEMIS",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(2),
				LastMessageNumber: 2,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 2,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, speedIncreased, applied),
				},
			},
		},
		{
			"decrease speed",
			"00000000-0000-4000-8000-000000000103",
			[]envelope{
				launch(1, "Falcon-9", 500, "ARTEMIS"),
				increase(2, 3000),
			},
			decrease(3, 2500),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000103",
				Type:              "Falcon-9",
				Speed:             1000,
				Mission:           "ARTEMIS",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(3),
				LastMessageNumber: 3,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 3,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, speedIncreased, applied),
					record(3, speedDecreased, applied),
				},
			},
		},
		{
			"change mission",
			"00000000-0000-4000-8000-000000000104",
			[]envelope{
				launch(1, "Falcon-9", 500, "ARTEMIS"),
				increase(2, 3000),
				decrease(3, 2500),
			},
			changeMission(4, "SHUTTLE_MIR"),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000104",
				Type:              "Falcon-9",
				Speed:             1000,
				Mission:           "SHUTTLE_MIR",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(4),
				LastMessageNumber: 4,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 4,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, speedIncreased, applied),
					record(3, speedDecreased, applied),
					record(4, missionChanged, applied),
				},
			},
		},
		{
			"explode",
			"00000000-0000-4000-8000-000000000105",
			[]envelope{
				launch(1, "Falcon-9", 500, "ARTEMIS"),
				increase(2, 3000),
				decrease(3, 2500),
				changeMission(4, "SHUTTLE_MIR"),
			},
			explode(5, "ENGINE_FAILURE"),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000105",
				Type:              "Falcon-9",
				Speed:             1000,
				Mission:           "SHUTTLE_MIR",
				Status:            statusExploded,
				ExplosionReason:   "ENGINE_FAILURE",
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(5),
				LastMessageNumber: 5,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 5,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, speedIncreased, applied),
					record(3, speedDecreased, applied),
					record(4, missionChanged, applied),
					record(5, exploded, applied),
				},
			},
		},
		{
			"decrease below zero stops at zero",
			"00000000-0000-4000-8000-000000000106",
			[]envelope{
				launch(1, "Kestrel", 100, "LEO"),
			},
			decrease(2, 500),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000106",
				Type:              "Kestrel",
				Speed:             0,
				Mission:           "LEO",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(2),
				LastMessageNumber: 2,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 2,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, speedDecreased, applied),
				},
			},
		},
		{
			"increase from zero",
			"00000000-0000-4000-8000-000000000107",
			[]envelope{
				launch(1, "Kestrel", 100, "LEO"),
				decrease(2, 500),
			},
			increase(3, 30),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000107",
				Type:              "Kestrel",
				Speed:             30,
				Mission:           "LEO",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(3),
				LastMessageNumber: 3,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 3,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, speedDecreased, applied),
					record(3, speedIncreased, applied),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sendAll(t, tt.channel, tt.given)

			got := send(t, tt.channel, tt.message)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantRocket, getRocket(t, tt.channel))
			assert.Equal(t, tt.wantMessages, getMessages(t, tt.channel))
		})
	}
}

func TestOutOfOrderDelivery(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		channel      string
		given        []envelope
		message      envelope
		want         outcomeResponse
		wantRocket   rocket
		wantMessages messagesPage
	}{
		{
			"launch fills the gap",
			"00000000-0000-4000-8000-000000000201",
			[]envelope{
				increase(3, 100),
				changeMission(2, "APOLLO"),
				decrease(4, 50),
			},
			launch(1, "Saturn-V", 1000, "GEMINI"),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000201",
				Type:              "Saturn-V",
				Speed:             1050,
				Mission:           "APOLLO",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(4),
				LastMessageNumber: 4,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 4,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, missionChanged, applied),
					record(3, speedIncreased, applied),
					record(4, speedDecreased, applied),
				},
			},
		},
		{
			"message after a gap is buffered",
			"00000000-0000-4000-8000-000000000202",
			[]envelope{
				increase(3, 100),
				changeMission(2, "APOLLO"),
				decrease(4, 50),
				launch(1, "Saturn-V", 1000, "GEMINI"),
			},
			increase(6, 200),
			outcomeResponse{
				Outcome: buffered,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000202",
				Type:              "Saturn-V",
				Speed:             1050,
				Mission:           "APOLLO",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(4),
				LastMessageNumber: 4,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 5,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, missionChanged, applied),
					record(3, speedIncreased, applied),
					record(4, speedDecreased, applied),
					record(6, speedIncreased, pending),
				},
			},
		},
		{
			"missing message releases the buffer",
			"00000000-0000-4000-8000-000000000203",
			[]envelope{
				increase(3, 100),
				changeMission(2, "APOLLO"),
				decrease(4, 50),
				launch(1, "Saturn-V", 1000, "GEMINI"),
				increase(6, 200),
			},
			decrease(5, 25),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000203",
				Type:              "Saturn-V",
				Speed:             1225,
				Mission:           "APOLLO",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(6),
				LastMessageNumber: 6,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 6,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, missionChanged, applied),
					record(3, speedIncreased, applied),
					record(4, speedDecreased, applied),
					record(5, speedDecreased, applied),
					record(6, speedIncreased, applied),
				},
			},
		},
		{
			"in order",
			"00000000-0000-4000-8000-000000000204",
			[]envelope{
				launch(1, "Atlas", 700, "MERCURY"),
				increase(2, 300),
				changeMission(3, "VOSTOK"),
				decrease(4, 900),
				increase(5, 40),
			},
			explode(6, "ENGINE_FAILURE"),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000204",
				Type:              "Atlas",
				Speed:             140,
				Mission:           "VOSTOK",
				Status:            statusExploded,
				ExplosionReason:   "ENGINE_FAILURE",
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(6),
				LastMessageNumber: 6,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 6,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, speedIncreased, applied),
					record(3, missionChanged, applied),
					record(4, speedDecreased, applied),
					record(5, speedIncreased, applied),
					record(6, exploded, applied),
				},
			},
		},
		{
			"shuffled with redeliveries matches in order",
			"00000000-0000-4000-8000-000000000205",
			[]envelope{
				increase(5, 40),
				changeMission(3, "VOSTOK"),
				explode(6, "ENGINE_FAILURE"),
				launch(1, "Atlas", 700, "MERCURY"),
				decrease(4, 900),
				increase(2, 300),
				changeMission(3, "VOSTOK"),
			},
			explode(6, "ENGINE_FAILURE"),
			outcomeResponse{
				Outcome: duplicate,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000205",
				Type:              "Atlas",
				Speed:             140,
				Mission:           "VOSTOK",
				Status:            statusExploded,
				ExplosionReason:   "ENGINE_FAILURE",
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(6),
				LastMessageNumber: 6,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 6,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, speedIncreased, applied),
					record(3, missionChanged, applied),
					record(4, speedDecreased, applied),
					record(5, speedIncreased, applied),
					record(6, exploded, applied),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sendAll(t, tt.channel, tt.given)

			got := send(t, tt.channel, tt.message)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantRocket, getRocket(t, tt.channel))
			assert.Equal(t, tt.wantMessages, getMessages(t, tt.channel))
		})
	}
}

func TestInvalidTransitions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		channel      string
		given        []envelope
		message      envelope
		want         outcomeResponse
		wantRocket   rocket
		wantMessages messagesPage
	}{
		{
			"launch after an ignored explosion",
			"00000000-0000-4000-8000-000000000401",
			[]envelope{
				explode(1, "PRESSURE_VESSEL_FAILURE"),
			},
			launch(2, "Vega", 800, "LUNA"),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000401",
				Type:              "Vega",
				Speed:             800,
				Mission:           "LUNA",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(2),
				UpdatedAt:         messageTime(2),
				LastMessageNumber: 2,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 2,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, exploded, ignored),
					record(2, launched, applied),
				},
			},
		},
		{
			"launch after an ignored speed change",
			"00000000-0000-4000-8000-000000000402",
			[]envelope{
				increase(1, 999),
			},
			launch(2, "Soyuz", 100, "MIR"),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000402",
				Type:              "Soyuz",
				Speed:             100,
				Mission:           "MIR",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(2),
				UpdatedAt:         messageTime(2),
				LastMessageNumber: 2,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 2,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, speedIncreased, ignored),
					record(2, launched, applied),
				},
			},
		},
		{
			"second launch",
			"00000000-0000-4000-8000-000000000403",
			[]envelope{
				launch(1, "Ariane", 500, "ROSETTA"),
			},
			launch(2, "Delta", 9000, "VOYAGER"),
			outcomeResponse{
				Outcome: ignored,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000403",
				Type:              "Ariane",
				Speed:             500,
				Mission:           "ROSETTA",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(1),
				LastMessageNumber: 2,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 2,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, launched, ignored),
				},
			},
		},
		{
			"speed increase after explosion",
			"00000000-0000-4000-8000-000000000404",
			[]envelope{
				launch(1, "Titan", 2000, "CASSINI"),
				explode(2, "STAGE_SEPARATION"),
			},
			increase(3, 100),
			outcomeResponse{
				Outcome: ignored,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000404",
				Type:              "Titan",
				Speed:             2000,
				Mission:           "CASSINI",
				Status:            statusExploded,
				ExplosionReason:   "STAGE_SEPARATION",
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(2),
				LastMessageNumber: 3,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 3,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, exploded, applied),
					record(3, speedIncreased, ignored),
				},
			},
		},
		{
			"speed decrease after explosion",
			"00000000-0000-4000-8000-000000000405",
			[]envelope{
				launch(1, "Titan", 2000, "CASSINI"),
				explode(2, "STAGE_SEPARATION"),
			},
			decrease(3, 100),
			outcomeResponse{
				Outcome: ignored,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000405",
				Type:              "Titan",
				Speed:             2000,
				Mission:           "CASSINI",
				Status:            statusExploded,
				ExplosionReason:   "STAGE_SEPARATION",
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(2),
				LastMessageNumber: 3,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 3,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, exploded, applied),
					record(3, speedDecreased, ignored),
				},
			},
		},
		{
			"mission change after explosion",
			"00000000-0000-4000-8000-000000000406",
			[]envelope{
				launch(1, "Titan", 2000, "CASSINI"),
				explode(2, "STAGE_SEPARATION"),
			},
			changeMission(3, "HUYGENS"),
			outcomeResponse{
				Outcome: ignored,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000406",
				Type:              "Titan",
				Speed:             2000,
				Mission:           "CASSINI",
				Status:            statusExploded,
				ExplosionReason:   "STAGE_SEPARATION",
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(2),
				LastMessageNumber: 3,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 3,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, exploded, applied),
					record(3, missionChanged, ignored),
				},
			},
		},
		{
			"second explosion",
			"00000000-0000-4000-8000-000000000407",
			[]envelope{
				launch(1, "Titan", 2000, "CASSINI"),
				explode(2, "STAGE_SEPARATION"),
			},
			explode(3, "ANOTHER_REASON"),
			outcomeResponse{
				Outcome: ignored,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000407",
				Type:              "Titan",
				Speed:             2000,
				Mission:           "CASSINI",
				Status:            statusExploded,
				ExplosionReason:   "STAGE_SEPARATION",
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(2),
				LastMessageNumber: 3,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 3,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, exploded, applied),
					record(3, exploded, ignored),
				},
			},
		},
		{
			"launch after explosion",
			"00000000-0000-4000-8000-000000000408",
			[]envelope{
				launch(1, "Titan", 2000, "CASSINI"),
				explode(2, "STAGE_SEPARATION"),
			},
			launch(3, "Titan-II", 1, "AGAIN"),
			outcomeResponse{
				Outcome: ignored,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000408",
				Type:              "Titan",
				Speed:             2000,
				Mission:           "CASSINI",
				Status:            statusExploded,
				ExplosionReason:   "STAGE_SEPARATION",
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(2),
				LastMessageNumber: 3,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 3,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, exploded, applied),
					record(3, launched, ignored),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sendAll(t, tt.channel, tt.given)

			got := send(t, tt.channel, tt.message)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantRocket, getRocket(t, tt.channel))
			assert.Equal(t, tt.wantMessages, getMessages(t, tt.channel))
		})
	}
}

func TestRedelivery(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		channel      string
		given        []envelope
		message      envelope
		want         outcomeResponse
		wantRocket   rocket
		wantMessages messagesPage
	}{
		{
			"applied message redelivered",
			"00000000-0000-4000-8000-000000000501",
			[]envelope{
				launch(1, "Electron", 100, "CAPSTONE"),
				increase(2, 50),
			},
			increase(2, 50),
			outcomeResponse{
				Outcome: duplicate,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000501",
				Type:              "Electron",
				Speed:             150,
				Mission:           "CAPSTONE",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(2),
				LastMessageNumber: 2,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 2,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, speedIncreased, applied),
				},
			},
		},
		{
			"redelivered with a different payload",
			"00000000-0000-4000-8000-000000000502",
			[]envelope{
				launch(1, "Electron", 100, "CAPSTONE"),
				increase(2, 50),
			},
			increase(2, 7000),
			outcomeResponse{
				Outcome: duplicate,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000502",
				Type:              "Electron",
				Speed:             150,
				Mission:           "CAPSTONE",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(2),
				LastMessageNumber: 2,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 2,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, speedIncreased, applied),
				},
			},
		},
		{
			"launch redelivered",
			"00000000-0000-4000-8000-000000000503",
			[]envelope{
				launch(1, "Electron", 100, "CAPSTONE"),
				increase(2, 50),
			},
			launch(1, "Electron", 100, "CAPSTONE"),
			outcomeResponse{
				Outcome: duplicate,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000503",
				Type:              "Electron",
				Speed:             150,
				Mission:           "CAPSTONE",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(2),
				LastMessageNumber: 2,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 2,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, speedIncreased, applied),
				},
			},
		},
		{
			"launch after a buffered message was redelivered",
			"00000000-0000-4000-8000-000000000504",
			[]envelope{
				increase(2, 50),
				increase(2, 50),
			},
			launch(1, "Electron", 100, "CAPSTONE"),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "00000000-0000-4000-8000-000000000504",
				Type:              "Electron",
				Speed:             150,
				Mission:           "CAPSTONE",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(2),
				LastMessageNumber: 2,
			},
			messagesPage{
				Metadata: pageMetadata{
					Page:         1,
					PageSize:     100,
					TotalRecords: 2,
					TotalPages:   1,
				},
				Data: []messageRecord{
					record(1, launched, applied),
					record(2, speedIncreased, applied),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sendAll(t, tt.channel, tt.given)

			got := send(t, tt.channel, tt.message)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantRocket, getRocket(t, tt.channel))
			assert.Equal(t, tt.wantMessages, getMessages(t, tt.channel))
		})
	}
}

func TestNotVisibleBeforeLaunch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		channel string
		given   []envelope
		message envelope
		want    outcomeResponse
	}{
		{
			"only buffered messages",
			"00000000-0000-4000-8000-000000000301",
			[]envelope{
				increase(3, 100),
				changeMission(2, "APOLLO"),
			},
			decrease(4, 50),
			outcomeResponse{
				Outcome: buffered,
			},
		},
		{
			"buffered message redelivered",
			"00000000-0000-4000-8000-000000000302",
			[]envelope{
				increase(2, 50),
			},
			increase(2, 50),
			outcomeResponse{
				Outcome: duplicate,
			},
		},
		{
			"explosion while awaiting launch",
			"00000000-0000-4000-8000-000000000303",
			nil,
			explode(1, "PRESSURE_VESSEL_FAILURE"),
			outcomeResponse{
				Outcome: ignored,
			},
		},
		{
			"speed change while awaiting launch",
			"00000000-0000-4000-8000-000000000304",
			nil,
			increase(1, 999),
			outcomeResponse{
				Outcome: ignored,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sendAll(t, tt.channel, tt.given)

			got := send(t, tt.channel, tt.message)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, notFound, getError(t, "/rockets/"+tt.channel))
			assert.Equal(t, notFound, getError(t, "/rockets/"+tt.channel+"/messages"))
		})
	}
}

func TestChannelIsCaseInsensitive(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		sendChannel string
		getChannel  string
		message     envelope
		want        outcomeResponse
		wantRocket  rocket
	}{
		{
			"sent in upper case, read in lower case",
			"ABCDEF00-0000-4000-8000-000000000601",
			"abcdef00-0000-4000-8000-000000000601",
			launch(1, "Antares", 300, "CYGNUS"),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "abcdef00-0000-4000-8000-000000000601",
				Type:              "Antares",
				Speed:             300,
				Mission:           "CYGNUS",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(1),
				LastMessageNumber: 1,
			},
		},
		{
			"sent in lower case, read in upper case",
			"abcdef00-0000-4000-8000-000000000602",
			"ABCDEF00-0000-4000-8000-000000000602",
			launch(1, "Antares", 300, "CYGNUS"),
			outcomeResponse{
				Outcome: applied,
			},
			rocket{
				Channel:           "abcdef00-0000-4000-8000-000000000602",
				Type:              "Antares",
				Speed:             300,
				Mission:           "CYGNUS",
				Status:            statusInFlight,
				LaunchedAt:        messageTime(1),
				UpdatedAt:         messageTime(1),
				LastMessageNumber: 1,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := send(t, tt.sendChannel, tt.message)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantRocket, getRocket(t, tt.getChannel))
		})
	}
}

func TestRejectedMessages(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		channel string
		body    string
		want    errorResult
	}{
		{
			"malformed json",
			"00000000-0000-4000-8000-000000000701",
			`{"metadata":`,
			errorResult{
				Status: http.StatusBadRequest,
				Body: errorResponse{
					Error: "invalid message: unexpected end of JSON input",
				},
			},
		},
		{
			"missing metadata",
			"00000000-0000-4000-8000-000000000702",
			`{"message":{"by":1}}`,
			errorResult{
				Status: http.StatusBadRequest,
				Body: errorResponse{
					Error: "invalid message: missing metadata",
				},
			},
		},
		{
			"missing message",
			"00000000-0000-4000-8000-000000000703",
			`{"metadata":{"channel":"00000000-0000-4000-8000-000000000703","messageNumber":1,"messageTime":"2026-12-15T10:00:01Z","messageType":"RocketLaunched"}}`,
			errorResult{
				Status: http.StatusBadRequest,
				Body: errorResponse{
					Error: "invalid message: missing message",
				},
			},
		},
		{
			"invalid channel",
			"00000000-0000-4000-8000-000000000704",
			`{"metadata":{"channel":"not-a-uuid","messageNumber":1,"messageTime":"2026-12-15T10:00:01Z","messageType":"RocketSpeedIncreased"},"message":{"by":1}}`,
			errorResult{
				Status: http.StatusBadRequest,
				Body: errorResponse{
					Error: `invalid message: invalid channel: "not-a-uuid"`,
				},
			},
		},
		{
			"message number zero",
			"00000000-0000-4000-8000-000000000705",
			`{"metadata":{"channel":"00000000-0000-4000-8000-000000000705","messageNumber":0,"messageTime":"2026-12-15T10:00:01Z","messageType":"RocketSpeedIncreased"},"message":{"by":1}}`,
			errorResult{
				Status: http.StatusBadRequest,
				Body: errorResponse{
					Error: "invalid message: invalid message number: 0",
				},
			},
		},
		{
			"unknown message type",
			"00000000-0000-4000-8000-000000000706",
			`{"metadata":{"channel":"00000000-0000-4000-8000-000000000706","messageNumber":1,"messageTime":"2026-12-15T10:00:01Z","messageType":"RocketRefueled"},"message":{}}`,
			errorResult{
				Status: http.StatusBadRequest,
				Body: errorResponse{
					Error: `unknown message type: "RocketRefueled"`,
				},
			},
		},
		{
			"launch without speed",
			"00000000-0000-4000-8000-000000000707",
			`{"metadata":{"channel":"00000000-0000-4000-8000-000000000707","messageNumber":1,"messageTime":"2026-12-15T10:00:01Z","messageType":"RocketLaunched"},"message":{"type":"Falcon-9","mission":"ARTEMIS"}}`,
			errorResult{
				Status: http.StatusBadRequest,
				Body: errorResponse{
					Error: "invalid message: RocketLaunched: invalid speed: missing launchSpeed",
				},
			},
		},
		{
			"negative speed change",
			"00000000-0000-4000-8000-000000000708",
			`{"metadata":{"channel":"00000000-0000-4000-8000-000000000708","messageNumber":1,"messageTime":"2026-12-15T10:00:01Z","messageType":"RocketSpeedIncreased"},"message":{"by":-5}}`,
			errorResult{
				Status: http.StatusBadRequest,
				Body: errorResponse{
					Error: "invalid message: RocketSpeedIncreased: invalid speed: -5",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := post(t, tt.body)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, notFound, getError(t, "/rockets/"+tt.channel+"/messages"))
		})
	}
}

func TestChannelErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		path string
		want errorResult
	}{
		{
			"unknown rocket",
			"/rockets/00000000-0000-4000-8000-000000000801",
			notFound,
		},
		{
			"messages of an unknown rocket",
			"/rockets/00000000-0000-4000-8000-000000000801/messages",
			notFound,
		},
		{
			"invalid channel",
			"/rockets/not-a-uuid",
			errorResult{
				Status: http.StatusBadRequest,
				Body: errorResponse{
					Error: `invalid channel: "not-a-uuid"`,
				},
			},
		},
		{
			"messages of an invalid channel",
			"/rockets/not-a-uuid/messages",
			errorResult{
				Status: http.StatusBadRequest,
				Body: errorResponse{
					Error: `invalid channel: "not-a-uuid"`,
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := getError(t, tt.path)

			assert.Equal(t, tt.want, got)
		})
	}
}

func TestListedRockets(t *testing.T) {
	t.Parallel()
	sendAll(t, "00000000-0000-4000-8000-000000000901", []envelope{
		launch(1, "Falcon-9", 500, "ARTEMIS"),
	})

	got := listRockets(t)

	assert.Contains(t, got, rocket{
		Channel:           "00000000-0000-4000-8000-000000000901",
		Type:              "Falcon-9",
		Speed:             500,
		Mission:           "ARTEMIS",
		Status:            statusInFlight,
		LaunchedAt:        messageTime(1),
		UpdatedAt:         messageTime(1),
		LastMessageNumber: 1,
	})
}

func TestHealthz(t *testing.T) {
	t.Parallel()
	rec := serve(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/healthz", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var got healthResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, healthResponse{
		Status: "ok",
	}, got)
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
		if err := testcontainers.TerminateContainer(db); err != nil {
			fmt.Fprintln(os.Stderr, "terminate postgres:", err)
		}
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
	router = httpapi.NewRouter(
		usecase.NewIngester(store),
		usecase.NewQueries(store),
		store,
	)
	return m.Run(), nil
}

func migrate(ctx context.Context, pool *pgxpool.Pool) (err error) {
	db := stdlib.OpenDBFromPool(pool)
	defer func() {
		if closeErr := db.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close migration connection: %w", closeErr)
		}
	}()
	return migrations.Up(ctx, db)
}

func launch(number uint64, rocketType string, speed int64, mission string) envelope {
	return message(number, launched, launchPayload{
		Type:        rocketType,
		LaunchSpeed: speed,
		Mission:     mission,
	})
}

func message(number uint64, kind string, payload any) envelope {
	return envelope{
		Metadata: metadata{
			MessageNumber: number,
			MessageTime:   messageTime(number),
			MessageType:   kind,
		},
		Message: payload,
	}
}

func messageTime(number uint64) time.Time {
	return time.Date(2026, time.December, 15, 10, 0, 0, 0, time.UTC).Add(time.Duration(number) * time.Second)
}

func record(number uint64, kind, state string) messageRecord {
	return messageRecord{
		MessageNumber: number,
		MessageType:   kind,
		MessageTime:   messageTime(number),
		State:         state,
	}
}

func increase(number uint64, by int64) envelope {
	return message(number, speedIncreased, speedPayload{
		By: by,
	})
}

func decrease(number uint64, by int64) envelope {
	return message(number, speedDecreased, speedPayload{
		By: by,
	})
}

func changeMission(number uint64, mission string) envelope {
	return message(number, missionChanged, missionPayload{
		NewMission: mission,
	})
}

func explode(number uint64, reason string) envelope {
	return message(number, exploded, explodedPayload{
		Reason: reason,
	})
}

func sendAll(t *testing.T, channel string, messages []envelope) {
	t.Helper()
	for _, m := range messages {
		send(t, channel, m)
	}
}

func send(t *testing.T, channel string, m envelope) outcomeResponse {
	t.Helper()
	m.Metadata.Channel = channel
	body, err := json.Marshal(m)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/messages", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := serve(req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var got outcomeResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	return got
}

func serve(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func getRocket(t *testing.T, channel string) rocket {
	t.Helper()
	rec := serve(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/rockets/"+channel, nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var got rocket
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	return got
}

func getMessages(t *testing.T, channel string) messagesPage {
	t.Helper()
	rec := serve(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/rockets/"+channel+"/messages", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var got messagesPage
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	for i, r := range got.Data {
		assert.Equal(t, r.State != pending, r.ProcessedAt != nil, "message %d processedAt", r.MessageNumber)
		got.Data[i].ProcessedAt = nil
	}
	return got
}

func getError(t *testing.T, path string) errorResult {
	t.Helper()
	rec := serve(httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))

	var body errorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	return errorResult{
		Status: rec.Code,
		Body:   body,
	}
}

func post(t *testing.T, body string) errorResult {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/messages", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := serve(req)

	var got errorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got), rec.Body.String())
	return errorResult{
		Status: rec.Code,
		Body:   got,
	}
}

func listRockets(t *testing.T) []rocket {
	t.Helper()
	rec := serve(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/rockets", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var got []rocket
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	return got
}
